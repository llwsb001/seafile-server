package seafserver

import (
	"context"
	"database/sql"

	"github.com/haiwen/seafile-server/fileserver/commitmgr"
	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
)

const createFileWriteQueue = `CREATE TABLE IF NOT EXISTS GoFileWriteQueue (
	repo_id TEXT PRIMARY KEY,
	head_id TEXT NOT NULL
)`

// EnsureFileWriteQueue makes the core's committed work visible to fileserver.
func EnsureFileWriteQueue(ctx context.Context, db *sql.DB) error {
	ddl := createFileWriteQueue
	if dbutil.MySQL(db) {
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='GoFileWriteQueue')").Scan(&exists); err != nil {
			return err
		}
		if exists {
			rows, err := db.QueryContext(ctx, "SELECT repo_id, head_id FROM GoFileWriteQueue LIMIT 0")
			if err != nil {
				return err
			}
			return rows.Close()
		}
		ddl = "CREATE TABLE IF NOT EXISTS GoFileWriteQueue (repo_id CHAR(36) PRIMARY KEY, head_id CHAR(40) NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci"
	}
	_, err := db.ExecContext(ctx, ddl)
	return err
}

func publishFileWrite(ctx context.Context, conn *writeConn, oldHead string, commit *commitmgr.Commit) (bool, error) {
	changed, err := publishSQLiteBranch(ctx, conn, oldHead, commit)
	if err != nil || !changed {
		return changed, err
	}
	// MySQL DDL would implicitly commit the branch update. Its queue is created at startup.
	if !conn.mysql {
		if _, err := conn.ExecContext(ctx, createFileWriteQueue); err != nil {
			return false, err
		}
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO GoFileWriteQueue (repo_id, head_id) VALUES (?, ?)`+conn.upsert("head_id"), commit.RepoID, commit.CommitID)
	return err == nil, err
}

// FileWriteJob identifies the latest queued commit for a library.
type FileWriteJob struct {
	RepoID  string
	HeadID  string
	Deleted bool
}

// PendingFileWrites reads committed work without holding a database connection during merges.
func PendingFileWrites(ctx context.Context, db *sql.DB) ([]FileWriteJob, error) {
	queueID := "q.repo_id"
	if dbutil.MySQL(db) {
		// C-created Branch tables can inherit a different collation. Compare
		// the ASCII UUID bytes without changing the existing table or index.
		queueID = "CAST(q.repo_id AS BINARY)"
	}
	rows, err := db.QueryContext(ctx, `SELECT q.repo_id, q.head_id, b.repo_id IS NULL
        FROM GoFileWriteQueue AS q LEFT JOIN Branch AS b ON b.repo_id = `+queueID+` AND b.name = 'master'
        ORDER BY q.repo_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []FileWriteJob
	for rows.Next() {
		var job FileWriteJob
		if err := rows.Scan(&job.RepoID, &job.HeadID, &job.Deleted); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// FinishFileWrite clears the completed revision and preserves any newer publication.
func FinishFileWrite(ctx context.Context, db *sql.DB, job FileWriteJob) error {
	_, err := db.ExecContext(ctx, `DELETE FROM GoFileWriteQueue WHERE repo_id = ? AND head_id = ?`, job.RepoID, job.HeadID)
	return err
}
