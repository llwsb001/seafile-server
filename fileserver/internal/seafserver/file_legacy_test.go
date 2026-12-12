package seafserver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/haiwen/seafile-server/fileserver/fsmgr"
	"github.com/haiwen/seafile-server/fileserver/repomgr"
)

func TestLegacyWriteKeepsHistoryWhenRootRepeats(t *testing.T) {
	const id = "09f7d8cc-6ff4-4eca-adcc-4efe866ebd99"
	reader := NewReader(nil, t.TempDir())
	writer := fileWriter{reader: reader}
	tree := &fileTree{reader: reader, repo: &repomgr.Repo{ID: id}, user: "owner", now: 1700000000}
	initial := newInitialRepoCommit(id, fsmgr.EmptySha1, "legacy", "", "initial", tree.user, 0, tree.now-1)
	parent := initial
	var first string
	for _, b := range []string{"a", "b", "a"} {
		tree.root = strings.Repeat(b, 40)
		next, err := writer.prepareCommitAfter(tree, "Modified file", parent)
		if err != nil || next.ParentID.String != parent.CommitID {
			t.Fatalf("stage v0 write: %+v, %v", next, err)
		}
		if first == "" {
			first = next.CommitID
		}
		parent = next
	}
	original, err := reader.Commit(id, first)
	if err != nil || original.ParentID.String != initial.CommitID || first == parent.CommitID {
		t.Fatalf("revisiting a v0 root rewrote history: %+v, %v", original, err)
	}
}

func TestLegacyFileRPCOverwriteAndTransfer(t *testing.T) {
	const (
		owner  = "owner@example.test"
		legacy = "09f7d8cc-6ff4-4eca-adcc-4efe866ebd99"
		size   = 1<<20 + 7
	)
	ctx := context.Background()
	db, dir := openFileWriteFixture(t)
	reader := NewReader(db, dir)
	initial := newInitialRepoCommit(legacy, fsmgr.EmptySha1, "legacy", "", "initial", owner, 0, 1700000000)
	if err := reader.writeInitialRepoCommit(initial); err != nil {
		t.Fatal(err)
	}
	if _, err := withWrite(ctx, db, func(conn *writeConn) (bool, error) {
		return true, publishInitialRepo(ctx, conn, initial, owner)
	}); err != nil {
		t.Fatal(err)
	}
	created, rpcErr := reader.createRepo(ctx, db, fileWriteRPCArgs(t, "modern", "", owner))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	modern := created.(string)
	config := NewServerConfig(db, []byte("[fileserver]\nfixed_block_size=1\n"))
	handlers, stop := reader.FileWriteRPCHandlers(ctx, db, nil, false, NewUserQuota(db, config), NewRepoPasswords(reader), FileMoveLimits{})
	defer stop()
	call := func(method string, args []json.RawMessage) {
		t.Helper()
		if _, rpcErr := handlers[method](ctx, args); rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
	}
	current := func(id string, version int) *repomgr.Repo {
		t.Helper()
		repo, err := reader.Repo(ctx, id)
		if err != nil || repo.Version != version {
			t.Fatalf("repo: %+v, %v", repo, err)
		}
		return repo
	}
	if err := os.Mkdir(reader.stagedImportRoot, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(reader.stagedImportRoot, "upload")
	stage := func(b byte, n int) {
		t.Helper()
		if err := os.WriteFile(path, bytes.Repeat([]byte{b}, n), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call("seafile_post_dir", fileWriteRPCArgs(t, legacy, "/", "docs", owner))
	stage('a', size)
	call("seafile_post_file", fileWriteRPCArgs(t, legacy, path, "/docs", "file", owner))
	first := current(legacy, 0)
	if ok, err := StoreSQLiteRepoStats(ctx, db, legacy, first.HeadCommitID, size, 1); !ok || err != nil {
		t.Fatalf("record size: %v, %v", ok, err)
	}
	if _, err := db.Exec("INSERT INTO UserQuota (user, quota) VALUES (?, ?)", owner, size+1); err != nil {
		t.Fatal(err)
	}
	put := append(fileWriteRPCArgs(t, legacy, path, "/docs", "file", owner), json.RawMessage("null"))
	stage('b', size+1)
	if _, rpcErr := handlers["seafile_put_file"](ctx, put); rpcErr == nil || rpcErr.Code != 519 || current(legacy, 0).HeadCommitID != first.HeadCommitID {
		t.Fatalf("over-quota PUT: %v", rpcErr)
	}
	// A v0 directory does not have a size field. Replacing an equal-sized
	// file must use the old file object, for both PUT and batch replacement.
	stage('b', size)
	call("seafile_put_file", put)
	stage('c', size)
	paths, err := json.Marshal([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	batch := fileWriteRPCArgs(t, legacy, "/docs", `["file"]`, string(paths), owner)
	call("seafile_post_multi_files", append(batch, json.RawMessage("1")))
	if _, err := db.Exec("DELETE FROM UserQuota WHERE user = ?", owner); err != nil {
		t.Fatal(err)
	}
	readFile := func(repo *repomgr.Repo, folder string) *fsmgr.Seafile {
		t.Helper()
		dir, rpcErr := reader.directoryByPath(repo, repo.RootID, folder)
		if rpcErr != nil || dir.Version != repo.Version || len(dir.Entries) != 1 {
			t.Fatalf("directory %s: %+v, %v", folder, dir, rpcErr)
		}
		file, err := fsmgr.ReadVerifiedSeafile(reader.fs, repo.StoreID, dir.Entries[0].ID, repo.Version)
		if err != nil || file.FileSize != size || len(file.BlkIDs) != 1 {
			t.Fatalf("file: %+v, %v", file, err)
		}
		var data bytes.Buffer
		if err := reader.ReadBlock(repo, file.BlkIDs[0], &data); err != nil || !bytes.Equal(data.Bytes(), bytes.Repeat([]byte{'c'}, size)) {
			t.Fatalf("wrong block contents: %v", err)
		}
		return file
	}
	v0 := readFile(current(legacy, 0), "docs")
	copyArgs := fileWriteRPCArgs(t, legacy, "/", `["docs"]`, modern, "/", `["mirror"]`, owner)
	call("seafile_copy_file", append(copyArgs, json.RawMessage("0"), json.RawMessage("1")))
	v1 := readFile(current(modern, 1), "mirror")
	if v1.FileID == v0.FileID || !slices.Equal(v1.BlkIDs, v0.BlkIDs) {
		t.Fatalf("cross-format copy: %+v -> %+v", v0, v1)
	}
	moveArgs := fileWriteRPCArgs(t, modern, "/", `["mirror"]`, legacy, "/", `["back"]`)
	moveArgs = append(moveArgs, json.RawMessage("0"), fileWriteRPCArgs(t, owner)[0], json.RawMessage("0"), json.RawMessage("1"))
	call("seafile_move_file", moveArgs)
	if back := readFile(current(legacy, 0), "back"); back.FileID != v0.FileID || current(modern, 1).RootID != fsmgr.EmptySha1 {
		t.Fatal("move back to v0 did not preserve the file and remove the source")
	}
}
