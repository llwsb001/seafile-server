// Package dbutil opens the two databases shared by the Go server and fileserver.
package dbutil

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/haiwen/seafile-server/fileserver/option"
)

func MySQL(db *sql.DB) bool {
	if db == nil {
		return false
	}
	_, ok := db.Driver().(*mysql.MySQLDriver)
	return ok
}

var (
	schemaName = regexp.MustCompile("^[a-zA-Z0-9_$-]{1,64}$")
	charset    = regexp.MustCompile("^[a-zA-Z0-9_]+(,[a-zA-Z0-9_]+)*$")
)

// OpenMySQL uses a typed connector so credentials never become SQL or a loggable DSN.
// Only the Go core uses ANSI quoted identifiers and SQL concatenation.
func OpenMySQL(ctx context.Context, opt *option.DBOption, name string, native bool) (*sql.DB, error) {
	if !schemaName.MatchString(name) || opt.Port < 1 || opt.Port > 65535 {
		return nil, errors.New("invalid MySQL database name or port")
	}
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(opt.Host, strconv.Itoa(opt.Port))
	cfg.User, cfg.Passwd, cfg.DBName = opt.User, opt.Password, name
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 5*time.Second, time.Minute, time.Minute
	cfg.Params = make(map[string]string)
	if opt.Charset != "" {
		if !charset.MatchString(opt.Charset) {
			return nil, errors.New("invalid MySQL character set")
		}
		cfg.Params["charset"] = opt.Charset
	}
	if native {
		cfg.ClientFoundRows = true
		cfg.Params["sql_mode"] = "CONCAT_WS(',', NULLIF(@@SESSION.sql_mode,''), 'ANSI_QUOTES', 'PIPES_AS_CONCAT')"
	}
	if opt.UseTLS {
		cfg.TLSConfig = "true"
		if opt.SkipVerify {
			cfg.TLSConfig = "skip-verify"
		} else {
			if opt.CaPath == "" {
				return nil, errors.New("ca_path is required for verified MySQL TLS")
			}
			pem, err := os.ReadFile(opt.CaPath)
			if err != nil {
				return nil, fmt.Errorf("read database CA: %w", err)
			}
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) {
				return nil, errors.New("invalid MySQL CA certificate")
			}
			cfg.TLSConfig = fmt.Sprintf("seafile-%x", sha256.Sum256(pem))
			if err := mysql.RegisterTLSConfig(cfg.TLSConfig, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}); err != nil {
				return nil, err
			}
		}
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to MySQL database %q: %w", name, err)
	}
	return db, nil
}

// Verify performs read-only schema probes, including on an installation before its first Go startup.
func Verify(ctx context.Context, core, ccnet *sql.DB) error {
	for _, probe := range []struct {
		db    *sql.DB
		query string
	}{
		{core, "SELECT r.repo_id,b.commit_id,i.name FROM Repo r JOIN Branch b USING(repo_id) JOIN RepoInfo i USING(repo_id) LIMIT 0"},
		{ccnet, "SELECT u.email, g.group_id, o.org_id FROM EmailUser u, `Group` g, Organization o LIMIT 0"},
	} {
		if probe.db == nil {
			continue
		}
		rows, err := probe.db.QueryContext(ctx, probe.query)
		if err != nil {
			return fmt.Errorf("verify MySQL schema: %w", err)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		// Rollback must cover all tables participating in cross-schema writes.
		var unsafe string
		err = probe.db.QueryRowContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' AND engine <> 'InnoDB' LIMIT 1").Scan(&unsafe)
		if err == nil {
			return fmt.Errorf("MySQL table %q requires InnoDB", unsafe)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}
