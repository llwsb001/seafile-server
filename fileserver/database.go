package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
	"github.com/haiwen/seafile-server/fileserver/internal/seafserver"
	"github.com/haiwen/seafile-server/fileserver/option"
)

func openDatabases(ctx context.Context, config *option.DBOption) (*sql.DB, *sql.DB, error) {
	if config.DBEngine == "sqlite" {
		return openSQLiteDatabases(ctx, absDataDir, ccnetDir)
	}
	ccnet, err := dbutil.OpenMySQL(ctx, config, config.CcnetDbName, false)
	if err != nil {
		return nil, nil, err
	}
	core, err := dbutil.OpenMySQL(ctx, config, config.SeafileDbName, false)
	if err != nil {
		ccnet.Close()
		return nil, nil, err
	}
	if option.UsesGoCore() {
		if err := dbutil.Verify(ctx, core, ccnet); err != nil {
			core.Close()
			ccnet.Close()
			return nil, nil, err
		}
	}
	return core, ccnet, nil
}

func openSQLiteDatabases(ctx context.Context, dataDir, groupsDir string) (*sql.DB, *sql.DB, error) {
	if groupsDir == "" {
		groupsDir = os.Getenv("CCNET_CONF_DIR")
	}
	if groupsDir == "" {
		return nil, nil, fmt.Errorf("SQLite fileserver requires -c or CCNET_CONF_DIR")
	}

	corePath := filepath.Join(dataDir, "seafile.db")
	core, err := seafserver.OpenSQLiteReadWrite(corePath)
	if err != nil {
		return nil, nil, fmt.Errorf("open SQLite database %q: %w", corePath, err)
	}
	// Fileserver shares this pool across readers and writers. Some existing
	// operations acquire another connection while they iterate a result set.
	core.SetMaxOpenConns(8)
	if err := verifySQLiteDatabase(ctx, core, corePath,
		"SELECT Repo.repo_id, Branch.commit_id FROM Repo JOIN Branch USING(repo_id) LIMIT 0"); err != nil {
		core.Close()
		return nil, nil, err
	}

	groupsPath := filepath.Join(groupsDir, "GroupMgr", "groupmgr.db")
	groups, err := seafserver.OpenSQLiteReadOnly(ctx, groupsPath)
	if err != nil {
		core.Close()
		return nil, nil, err
	}
	if err := verifySQLiteDatabase(ctx, groups, groupsPath,
		`SELECT g.group_id, u.user_name FROM "Group" g JOIN GroupUser u USING(group_id) LIMIT 0`); err != nil {
		groups.Close()
		core.Close()
		return nil, nil, err
	}
	return core, groups, nil
}

func verifySQLiteDatabase(ctx context.Context, db *sql.DB, path, query string) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("verify SQLite database %q: %w", path, err)
	}
	return rows.Close()
}
