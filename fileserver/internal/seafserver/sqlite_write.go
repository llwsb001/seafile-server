package seafserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"

	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
)

// OpenSQLiteReadWrite prepares a write pool for an existing SQLite database.
// SQLite opens the file on the first operation.
func OpenSQLiteReadWrite(dbPath string) (*sql.DB, error) {
	uri, err := sqliteFileURL(dbPath)
	if err != nil {
		return nil, err
	}
	uri.RawQuery = "mode=rw&_pragma=busy_timeout(250)"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

type writeConn struct {
	*sql.Conn
	mysql bool
}

// upsert updates only the specified fields of an existing repo_id.
// Column names are literals supplied by the caller.
func (c *writeConn) upsert(columns ...string) string {
	if len(columns) == 0 {
		if c.mysql {
			return " ON DUPLICATE KEY UPDATE repo_id=repo_id"
		}
		return " ON CONFLICT (repo_id) DO NOTHING"
	}
	update := " ON CONFLICT (repo_id) DO UPDATE SET "
	if c.mysql {
		update = " ON DUPLICATE KEY UPDATE "
	}
	fields := make([]string, len(columns))
	for i, column := range columns {
		fields[i] = column + "=excluded." + column
		if c.mysql {
			fields[i] = column + "=VALUES(" + column + ")"
		}
	}
	return update + strings.Join(fields, ", ")
}

// withWrite serializes read/modify/write operations with SQLite's immediate
// lock or InnoDB's serializable isolation. Keep the same connection through
// commit. A callback that returns false leaves the transaction uncommitted.
func withWrite(ctx context.Context, db *sql.DB, write func(*writeConn) (bool, error)) (bool, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	// A late cancellation must not hide whether SQLite began or committed the transaction.
	transaction := context.WithoutCancel(ctx)
	mysql := dbutil.MySQL(db)
	begin := "BEGIN IMMEDIATE"
	if mysql {
		if _, err := conn.ExecContext(transaction, "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"); err != nil {
			return false, err
		}
		begin = "START TRANSACTION"
	}
	if _, err := conn.ExecContext(transaction, begin); err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		// A failed SQLite COMMIT can leave the transaction active.
		if _, err := conn.ExecContext(transaction, "ROLLBACK"); err != nil {
			conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if ok, err := write(&writeConn{Conn: conn, mysql: mysql}); err != nil || !ok {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := conn.ExecContext(transaction, "COMMIT"); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}
