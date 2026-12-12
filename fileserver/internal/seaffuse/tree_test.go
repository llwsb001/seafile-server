package seaffuse

import (
	"bytes"
	"context"
	"crypto/sha1"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/haiwen/seafile-server/fileserver/commitmgr"
	"github.com/haiwen/seafile-server/fileserver/fsmgr"
	"github.com/haiwen/seafile-server/fileserver/internal/seafserver"
	"github.com/haiwen/seafile-server/fileserver/objstore"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

const (
	owner     = "owner@test"
	plain     = "11111111-1111-4111-8111-111111111111"
	encrypted = "22222222-2222-4222-8222-222222222222"
	virtual   = "33333333-3333-4333-8333-333333333333"
	library   = plain + "_资料_库"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func database(t *testing.T, path, ddl string) *sql.DB {
	t.Helper()
	check(t, os.MkdirAll(filepath.Dir(path), 0700))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(ddl)
	check(t, err)
	return db
}

func fixture(t *testing.T) (*node, *sql.DB, string) {
	t.Helper()
	data := t.TempDir()
	check(t, os.Mkdir(filepath.Join(data, "tmpfiles"), 0700))
	database(t, filepath.Join(data, "PeerMgr/usermgr.db"), `
		CREATE TABLE EmailUser(email TEXT);
		INSERT INTO EmailUser VALUES ('owner@test'), ('other@test'), ('OTHER@test'),
			('hidden@test'), ('excluded@test'), ('110@seafile_group'), ('..');`)
	database(t, filepath.Join(data, "GroupMgr/groupmgr.db"), "CREATE TABLE dummy(id INT)")
	database(t, filepath.Join(data, "OrgMgr/orgmgr.db"), "CREATE TABLE dummy(id INT)")
	db := database(t, filepath.Join(data, "seafile.db"), `
		CREATE TABLE Repo(repo_id TEXT);
		CREATE TABLE RepoOwner(repo_id TEXT, owner_id TEXT);
		CREATE TABLE Branch(repo_id TEXT, name TEXT, commit_id TEXT);
		CREATE TABLE VirtualRepo(repo_id TEXT);
	`)
	blocks := objstore.OpenFilesystem(data, "blocks")
	var ids []string
	for _, text := range []string{"abc", "defgh", "ij"} {
		id := fmt.Sprintf("%x", sha1.Sum([]byte(text)))
		check(t, blocks.Write(plain, id, strings.NewReader(text), false))
		ids = append(ids, id)
	}
	objects := objstore.OpenFilesystem(data, "fs")
	file, err := fsmgr.NewSeafile(1, 10, ids)
	check(t, err)
	var buf bytes.Buffer
	check(t, file.ToData(&buf))
	check(t, objects.Write(plain, file.FileID, &buf, false))
	sub, err := fsmgr.WriteCompatibleDirectory(objects, plain, 1, []*fsmgr.SeafDirent{
		fsmgr.NewDirent(file.FileID, "报告.txt", syscall.S_IFREG|0100, 4321, owner, 10),
		fsmgr.NewDirent("", "empty", syscall.S_IFREG, 1, owner, 0),
	})
	check(t, err)
	root, err := fsmgr.WriteCompatibleDirectory(objects, plain, 1, []*fsmgr.SeafDirent{
		fsmgr.NewDirent(sub, "docs", syscall.S_IFDIR, 1234, "", 0),
	})
	check(t, err)
	commits := objstore.OpenFilesystem(data, "commits")
	for _, id := range []string{plain, encrypted, virtual} {
		c := commitmgr.NewCommit(id, "", root, owner, id)
		c.Version, c.RepoName = 1, "资料/库"
		if id == encrypted {
			c.Encrypted = "true"
		}
		buf.Reset()
		check(t, c.ToData(&buf))
		check(t, commits.Write(id, c.CommitID, &buf, false))
		_, err = db.Exec("INSERT INTO Repo VALUES (?)", id)
		check(t, err)
		_, err = db.Exec("INSERT INTO RepoOwner VALUES (?, ?)", id, owner)
		check(t, err)
		_, err = db.Exec("INSERT INTO Branch VALUES (?, 'master', ?)", id, c.CommitID)
		check(t, err)
	}
	_, err = db.Exec("INSERT INTO VirtualRepo VALUES (?)", virtual)
	check(t, err)
	stores, err := seafserver.OpenStores(context.Background(), "sqlite", data, data, data)
	check(t, err)
	t.Cleanup(stores.Close)
	n := NewRoot(stores, data, "HIDDEN@test, excluded@test")
	fs.NewNodeFS(n, &fs.Options{})
	return n, db, data
}

func child(t *testing.T, parent *node, name string) *node {
	t.Helper()
	inode, errno := parent.Lookup(context.Background(), name, &fuse.EntryOut{})
	if errno != 0 {
		t.Fatalf("lookup %s: %v", name, errno)
	}
	return inode.Operations().(*node)
}

func listing(t *testing.T, n *node, want ...string) {
	t.Helper()
	stream, errno := n.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	defer stream.Close()
	var got []string
	for stream.HasNext() {
		d, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		got = append(got, d.Name)
	}
	if !slices.Equal(got, append([]string{".", ".."}, want...)) {
		t.Fatalf("listing %v, want %v", got, want)
	}
}

func TestOnlyRealAccountsAreMounted(t *testing.T) {
	root, db, data := fixture(t)
	// A new installation can omit the old LDAP table entirely.
	listing(t, root, "other@test", owner)
	database(t, filepath.Join(data, "PeerMgr/usermgr.db"), `
		CREATE TABLE LDAPUsers(email TEXT);
		INSERT INTO LDAPUsers VALUES ('historical@test');`)
	listing(t, root, "other@test", owner)
	for _, name := range []string{"110@seafile_group", "historical@test", "hidden@test"} {
		_, err := db.Exec("UPDATE RepoOwner SET owner_id = ? WHERE repo_id = ?", name, plain)
		check(t, err)
		if _, errno := root.Lookup(context.Background(), name, &fuse.EntryOut{}); errno != syscall.ENOENT {
			t.Errorf("lookup %s: %v", name, errno)
		}
		file := &node{tree: root.tree, parts: []string{name, library, "docs", "报告.txt"}}
		if _, _, errno := file.Open(context.Background(), syscall.O_RDONLY); errno != syscall.ENOENT {
			t.Errorf("open under %s: %v", name, errno)
		}
	}
}

func TestVisibilityAndAttributes(t *testing.T) {
	root, _, _ := fixture(t)
	ctx := context.Background()
	listing(t, root, "other@test", owner)
	user := child(t, root, owner)
	listing(t, user, library)
	other := child(t, root, "other@test")
	listing(t, other)
	for _, tc := range []struct {
		parent *node
		name   string
	}{
		{root, "hidden@test"}, {root, "excluded@test"}, {root, "missing"}, {root, ".."},
		{user, "short"}, {user, plain + "_alias"}, {user, encrypted + "_资料_库"},
		{user, virtual + "_资料_库"}, {other, library},
	} {
		if _, errno := tc.parent.Lookup(ctx, tc.name, &fuse.EntryOut{}); errno != syscall.ENOENT {
			t.Errorf("lookup %q: %v", tc.name, errno)
		}
	}
	repo := child(t, user, library)
	listing(t, repo, "docs")
	docs := child(t, repo, "docs")
	listing(t, docs, "报告.txt", "empty")
	file := child(t, docs, "报告.txt")
	var attr fuse.AttrOut
	if errno := file.Getattr(ctx, nil, &attr); errno != 0 || attr.Size != 10 || attr.Mtime != 4321 || attr.Mode != syscall.S_IFREG|0744 {
		t.Fatalf("file attr: %+v %v", attr, errno)
	}
	if errno := docs.Getattr(ctx, nil, &attr); errno != 0 || attr.Mtime != 1234 || attr.Nlink != 2 || attr.Mode != syscall.S_IFDIR|0755 {
		t.Fatalf("dir attr: %+v %v", attr, errno)
	}
	if _, _, errno := docs.Open(ctx, syscall.O_RDONLY); errno != syscall.EISDIR {
		t.Fatalf("open directory: %v", errno)
	}
	for _, flags := range []uint32{syscall.O_WRONLY, syscall.O_RDWR, syscall.O_TRUNC, syscall.O_CREAT} {
		if _, _, errno := file.Open(ctx, flags); errno != syscall.EACCES {
			t.Errorf("open flags %d: %v", flags, errno)
		}
	}
}

func TestReadRangesAndPinnedVersion(t *testing.T) {
	root, db, data := fixture(t)
	docs := child(t, child(t, child(t, root, owner), library), "docs")
	ctx := context.Background()
	open := func(n *node) *handle {
		f, flags, errno := n.Open(ctx, syscall.O_RDONLY)
		if errno != 0 || flags&fuse.FOPEN_DIRECT_IO == 0 {
			t.Fatalf("open: %v flags=%d", errno, flags)
		}
		return f.(*handle)
	}
	read := func(h *handle, off int64, size int, want string) {
		result, errno := h.Read(ctx, make([]byte, size), off)
		if errno != 0 {
			t.Errorf("read at %d: %v", off, errno)
			return
		}
		defer result.Done()
		got, status := result.Bytes(nil)
		if status != fuse.OK || string(got) != want {
			t.Errorf("read at %d: %q %v, want %q", off, got, status, want)
		}
	}
	read(open(child(t, docs, "empty")), 0, 2, "")
	file := child(t, docs, "报告.txt")
	h := open(file)
	_, err := db.Exec("DELETE FROM Branch")
	check(t, err)
	if _, _, errno := file.Open(ctx, syscall.O_RDONLY); errno != syscall.ENOENT {
		t.Fatal("new open retained a stale head")
	}
	var group sync.WaitGroup
	for _, tc := range []struct {
		off  int64
		size int
		want string
	}{
		{2, 7, "cdefghi"}, {8, 10, "ij"}, {3, 5, "defgh"}, {0, 10, "abcdefghij"},
		{1, 0, ""}, {10, 4, ""}, {12, 1, ""},
	} {
		group.Add(1)
		go func() {
			defer group.Done()
			read(h, tc.off, tc.size, tc.want)
		}()
	}
	group.Wait()
	if _, errno := h.Read(ctx, make([]byte, 1), -1); errno != syscall.EINVAL {
		t.Errorf("negative offset: %v", errno)
	}
	id := h.file.BlkIDs[1]
	check(t, os.Remove(filepath.Join(data, "storage/blocks", plain, id[:2], id[2:])))
	if _, errno := h.Read(ctx, make([]byte, 8), 0); errno != syscall.EIO {
		t.Errorf("missing block: %v", errno)
	}
}
