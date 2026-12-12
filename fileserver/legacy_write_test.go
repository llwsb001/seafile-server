package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/haiwen/seafile-server/fileserver/blockmgr"
	"github.com/haiwen/seafile-server/fileserver/commitmgr"
	"github.com/haiwen/seafile-server/fileserver/fsmgr"
	"github.com/haiwen/seafile-server/fileserver/option"
	"github.com/haiwen/seafile-server/fileserver/repomgr"
)

func TestLegacyEncryptedUploadAndBlockCommit(t *testing.T) {
	root := t.TempDir()
	blockmgr.Init(root, root)
	fsmgr.Init(root, root, 1<<20)
	previous := option.DBType
	option.DBType = "sqlite"
	t.Cleanup(func() { option.DBType = previous })
	key := &seafileCrypt{version: 2, key: bytes.Repeat([]byte{0x12}, 32), iv: bytes.Repeat([]byte{0xab}, 16)}
	// The minimum-length window hits the break value before encryption.
	const boundary = 6 << 20
	input := make([]byte, boundary+3)
	input[boundary-1] = 0x13
	path := filepath.Join(root, "upload")
	if err := os.WriteFile(path, input, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan *indexFileResult, 1)
	if err := indexFileWorker(result, &indexFileRequest{
		ctx: context.Background(), repoID: mergeTestRepoID, version: 0, filePath: path, cryptKey: key,
	}); err != nil {
		t.Fatal(err)
	}
	upload := <-result
	if upload.err != nil || upload.size != int64(len(input)) {
		t.Fatalf("index upload: %+v", upload)
	}
	var ids []string
	for _, plain := range [][]byte{input[:boundary], input[boundary:]} {
		data, err := key.encrypt(plain)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha1.Sum(data)
		ids = append(ids, hex.EncodeToString(sum[:]))
	}
	file, err := fsmgr.GetSeafile(mergeTestRepoID, upload.fileID)
	if err != nil || file.Version != 0 || file.FileSize != uint64(len(input)) || !slices.Equal(file.BlkIDs, ids) {
		t.Fatalf("encrypted file: %+v, %v", file, err)
	}
	id, appErr := indexExistedFileBlocks(mergeTestRepoID, 0, ids, upload.size)
	if appErr != nil || id != upload.fileID {
		t.Fatalf("block commit returned %q, %v", id, appErr)
	}
	repo := &repomgr.Repo{ID: mergeTestRepoID, StoreID: mergeTestRepoID, Version: 0}
	dir, err := genDirRecursive(repo, []string{"folder", "nested"})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := fsmgr.GetDirentByPath(repo.ID, dir, "/folder/nested")
	if err != nil || leaf.ID != fsmgr.EmptySha1 || leaf.Mode != syscall.S_IFDIR {
		t.Fatalf("empty legacy directory: %+v, %v", leaf, err)
	}
	entry := fsmgr.NewDirent(id, "data", syscall.S_IFREG|0644, 1, "owner", upload.size)
	var names []string
	dir, err = postMultiFilesRecursive(repo, dir, "folder/nested", "owner", []*fsmgr.SeafDirent{entry}, false, &names)
	if err != nil {
		t.Fatal(err)
	}
	info, err := fsmgr.GetFileCountInfoByPath(repo.ID, dir, "/")
	if err != nil || info.Size != upload.size || info.FileCount != 1 || info.DirCount != 2 {
		t.Fatalf("legacy directory count: %+v, %v", info, err)
	}
	empty := fsmgr.NewDirent("", "data", entry.Mode, 2, "owner", 0)
	dir, err = putFileRecursive(repo, dir, "folder/nested", empty)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/folder", "/folder/nested"} {
		loaded, err := fsmgr.GetSeafdirByPath(repo.ID, dir, path)
		if err != nil || loaded.Version != 0 || len(loaded.Entries) != 1 {
			t.Fatalf("updated %q: %+v, %v", path, loaded, err)
		}
	}
}

func TestLegacyConflictFollowsMatchingParent(t *testing.T) {
	dbType, jwt := option.DBType, option.JWTPrivateKey
	option.DBType, option.JWTPrivateKey = "sqlite", ""
	t.Cleanup(func() { option.DBType, option.JWTPrivateKey = dbType, jwt })
	root := t.TempDir()
	fsmgr.Init(root, root, 1<<20)
	commitmgr.Init(root, root)
	save := func(parent, second, fileID, author string, timestamp int64) *commitmgr.Commit {
		t.Helper()
		id := fsmgr.EmptySha1
		if fileID != "" {
			dir, err := fsmgr.NewSeafdir(0, []*fsmgr.SeafDirent{
				fsmgr.NewDirent(fileID, "report.txt", syscall.S_IFREG|0644, 0, "", 0),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := fsmgr.SaveSeafdir(mergeTestRepoID, dir); err != nil {
				t.Fatal(err)
			}
			id = dir.DirID
		}
		commit := commitmgr.NewCanonicalCommit(mergeTestRepoID, parent, id, author, "update", timestamp)
		if second != "" {
			commit.SecondParentID.SetValid(second)
		}
		if err := commitmgr.Save(commit); err != nil {
			t.Fatal(err)
		}
		return commit
	}
	const modified = 1730000000
	base := save("", "", "", "initial", 1)
	local := save(base.CommitID, "", strings.Repeat("a", 40), "local", 2)
	remote := save(base.CommitID, "", strings.Repeat("b", 40), "author", modified)
	head := save(local.CommitID, remote.CommitID, strings.Repeat("b", 40), "merger", modified+1)
	opt := &mergeOptions{version: 0, remoteRepoID: mergeTestRepoID, remoteHead: head.CommitID}
	if err := mergeTrees(mergeTestRepoID, []string{base.RootID, local.RootID, head.RootID}, opt); err != nil {
		t.Fatal(err)
	}
	merged, err := fsmgr.GetSeafdir(mergeTestRepoID, opt.mergedRoot)
	if err != nil || !opt.conflict || merged.Version != 0 || len(merged.Entries) != 2 {
		t.Fatalf("legacy merge: %+v, %v", merged, err)
	}
	want := "report (SFConflict author " + time.Unix(modified, 0).Format("2006-01-02-15-04-05") + ").txt"
	if merged.Entries[1].Name != want || merged.Entries[1].ID != strings.Repeat("b", 40) {
		t.Fatalf("wrong conflict entry: %+v", merged.Entries[1])
	}
}
