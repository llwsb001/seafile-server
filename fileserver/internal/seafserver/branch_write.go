package seafserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/haiwen/seafile-server/fileserver/commitmgr"
)

// ErrSQLiteBranchChanged indicates that the caller must reload the current head.
var ErrSQLiteBranchChanged = errors.New("head commit id has changed")

// PublishSQLiteBranch publishes an already stored commit and its metadata in one
// transaction. The returned bool indicates whether it advanced the master branch.
func PublishSQLiteBranch(ctx context.Context, db *sql.DB, oldHead string, commit *commitmgr.Commit) (bool, error) {
	return PublishBranch(ctx, db, oldHead, commit, "", nil)
}

var ErrGCChanged = errors.New("the store was collected during upload")

// PublishBranch validates the upload generation and branch head in one transaction.
func PublishBranch(ctx context.Context, db *sql.DB, oldHead string, commit *commitmgr.Commit, storeID string, generation *string) (bool, error) {
	return withWrite(ctx, db, func(conn *writeConn) (bool, error) {
		if generation != nil && conn.mysql {
			if storeID == "" {
				storeID = commit.RepoID
			}
			var current sql.NullString
			err := conn.QueryRowContext(ctx, "SELECT gc_id FROM GCID WHERE repo_id=? FOR UPDATE", storeID).Scan(&current)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return false, err
			}
			if current.String != *generation {
				return false, ErrGCChanged
			}
		}
		return publishSQLiteBranch(ctx, conn, oldHead, commit)
	})
}

func publishSQLiteBranch(ctx context.Context, conn *writeConn, oldHead string, commit *commitmgr.Commit) (bool, error) {
	if oldHead == commit.CommitID {
		var head string
		err := conn.QueryRowContext(ctx, "SELECT commit_id FROM Branch WHERE repo_id = ? AND name = 'master'",
			commit.RepoID).Scan(&head)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && head != oldHead) {
			return false, ErrSQLiteBranchChanged
		}
		return false, err
	}

	result, err := conn.ExecContext(ctx, `UPDATE Branch SET commit_id = ?
			WHERE repo_id = ? AND name = 'master' AND commit_id = ?`, commit.CommitID, commit.RepoID, oldHead)
	if err != nil {
		return false, fmt.Errorf("update branch: %w", err)
	}
	matched, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if matched == 0 {
		return false, ErrSQLiteBranchChanged
	}

	updateTime := commit.Ctime
	if updateTime == 0 {
		updateTime = time.Now().Unix()
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO RepoInfo
			(repo_id, name, update_time, version, is_encrypted, last_modifier) VALUES (?, ?, ?, ?, ?, ?)`+conn.upsert("name", "update_time", "version", "is_encrypted", "last_modifier"),
		commit.RepoID, commit.RepoName, updateTime, commit.Version, commit.Encrypted == "true", commit.CreatorName)
	if err != nil {
		return false, fmt.Errorf("update repository metadata: %w", err)
	}
	return true, nil
}
