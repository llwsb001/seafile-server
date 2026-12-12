// Package seaffuse exposes the current heads of users' own unencrypted libraries.
package seaffuse

import (
	"context"
	"errors"
	"log"
	"math"
	"slices"
	"strings"
	"syscall"

	"github.com/haiwen/seafile-server/fileserver/fsmgr"
	"github.com/haiwen/seafile-server/fileserver/internal/seafserver"
	"github.com/haiwen/seafile-server/fileserver/objstore"
	"github.com/haiwen/seafile-server/fileserver/repomgr"
	"github.com/haiwen/seafile-server/fileserver/utils"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

type tree struct {
	stores   *seafserver.Stores
	reader   *seafserver.Reader
	blocks   *objstore.ObjectStore
	excluded map[string]bool
}

type node struct {
	fs.Inode
	*tree
	parts []string
}

// NewRoot uses the server's existing pools. The caller closes them after unmount.
func NewRoot(stores *seafserver.Stores, dataDir, excluded string) *node {
	t := &tree{
		stores:   stores,
		reader:   seafserver.NewReader(stores.Core, dataDir),
		blocks:   objstore.OpenFilesystem(dataDir, "blocks"),
		excluded: make(map[string]bool),
	}
	for _, name := range strings.Fields(strings.ReplaceAll(excluded, ",", " ")) {
		t.excluded[strings.ToLower(name)] = true
	}
	return &node{tree: t}
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func (t *tree) visible(name string) bool {
	return validName(name) && !t.excluded[strings.ToLower(name)]
}

func libraryName(repo *repomgr.Repo) string {
	return repo.ID + "_" + strings.ReplaceAll(repo.Name, "/", "_")
}

// Listing and direct lookups must enforce the same visibility rules. Use the
// name and encryption flag from the same commit as the root, even if RepoInfo
// is missing or stale.
func (t *tree) libraries(ctx context.Context, user, name string) ([]*repomgr.Repo, error) {
	query := `SELECT r.repo_id, b.commit_id, o.owner_id
		FROM RepoOwner o JOIN Repo r ON r.repo_id = o.repo_id
		JOIN Branch b ON b.repo_id = r.repo_id AND b.name = 'master'
		LEFT JOIN VirtualRepo v ON v.repo_id = r.repo_id
		WHERE o.owner_id = ? AND v.repo_id IS NULL`
	args := []any{user}
	if name != "" {
		if len(name) < 37 || name[36] != '_' || !utils.IsValidUUID(name[:36]) {
			return nil, nil
		}
		query += " AND r.repo_id = ?"
		args = append(args, name[:36])
	}
	rows, err := t.stores.Core.QueryContext(ctx, query+" ORDER BY r.repo_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []*repomgr.Repo
	for rows.Next() {
		var id, head, owner string
		if err := rows.Scan(&id, &head, &owner); err != nil {
			return nil, err
		}
		if owner != user {
			continue
		}
		c, err := t.reader.Commit(id, head)
		if err != nil {
			if name != "" {
				return nil, err
			}
			log.Printf("skipping unreadable library %s: %v", id, err)
			continue
		}
		if c.Encrypted == "true" || c.RepoID != id || c.CommitID != head {
			continue
		}
		repo := &repomgr.Repo{ID: id, StoreID: id, RootID: c.RootID, Version: c.Version, Name: c.RepoName}
		label := libraryName(repo)
		if validName(label) && (name == "" || name == label) {
			repos = append(repos, repo)
		}
	}
	return repos, rows.Err()
}

type entry struct {
	attr    fuse.Attr
	dir     *fsmgr.SeafDir
	file    *fsmgr.Seafile
	storeID string
}

func ioError(err error) syscall.Errno {
	if errors.Is(err, context.Canceled) {
		return syscall.EINTR
	}
	log.Printf("seaf-fuse: %v", err)
	return syscall.EIO
}

func (n *node) resolve(ctx context.Context) (entry, syscall.Errno) {
	top := entry{attr: fuse.Attr{Mode: syscall.S_IFDIR | 0755, Nlink: 2, Size: 4096}}
	if len(n.parts) == 0 {
		return top, 0
	}
	user := n.parts[0]
	if !n.visible(user) {
		return entry{}, syscall.ENOENT
	}
	users, err := n.stores.Identity.UserEmails(ctx, user)
	if err != nil {
		return entry{}, ioError(err)
	}
	if len(users) == 0 {
		return entry{}, syscall.ENOENT
	}
	if len(n.parts) == 1 {
		return top, 0
	}
	repos, err := n.libraries(ctx, user, n.parts[1])
	if err != nil {
		return entry{}, ioError(err)
	}
	if len(repos) == 0 {
		return entry{}, syscall.ENOENT
	}
	return n.walk(repos[0], n.parts[2:])
}

func (t *tree) walk(repo *repomgr.Repo, path []string) (entry, syscall.Errno) {
	dent := &fsmgr.SeafDirent{ID: repo.RootID, Mode: syscall.S_IFDIR}
	for _, name := range path {
		if dent.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			return entry{}, syscall.ENOTDIR
		}
		dir, err := t.reader.Directory(repo, dent.ID)
		if err != nil {
			return entry{}, ioError(err)
		}
		i := slices.IndexFunc(dir.Entries, func(d *fsmgr.SeafDirent) bool { return d.Name == name })
		if i < 0 {
			return entry{}, syscall.ENOENT
		}
		dent = dir.Entries[i]
	}
	e := entry{storeID: repo.StoreID}
	e.attr.Mode = dent.Mode & (syscall.S_IFMT | 0777)
	if repo.Version != 0 {
		e.attr.Mtime = uint64(dent.Mtime)
	}
	switch dent.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		dir, err := t.reader.Directory(repo, dent.ID)
		if err != nil {
			return entry{}, ioError(err)
		}
		e.dir = dir
		e.attr.Mode |= 0755
		e.attr.Nlink = 2
		// sizeof(SeafDirent) in the 64-bit Linux C implementation.
		e.attr.Size = uint64(len(dir.Entries)+2) * 88
	case syscall.S_IFREG:
		file, err := t.reader.File(repo, dent.ID)
		if err != nil {
			return entry{}, ioError(err)
		}
		if file.FileSize > math.MaxInt64 {
			return entry{}, syscall.EIO
		}
		e.file = file
		e.attr.Mode |= 0644
		e.attr.Nlink = 1
		e.attr.Size = file.FileSize
	default:
		return entry{}, syscall.ENOENT
	}
	return e, 0
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !validName(name) {
		return nil, syscall.ENOENT
	}
	child := &node{tree: n.tree, parts: append(slices.Clip(n.parts), name)}
	e, errno := child.resolve(ctx)
	if errno != 0 {
		return nil, errno
	}
	out.Attr = e.attr
	return n.NewInode(ctx, child, fs.StableAttr{Mode: e.attr.Mode}), 0
}

func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if h, ok := f.(*handle); ok {
		out.Attr = h.attr
		return 0
	}
	e, errno := n.resolve(ctx)
	out.Attr = e.attr
	return errno
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	e, errno := n.resolve(ctx)
	if errno != 0 {
		return nil, errno
	}
	entries := []fuse.DirEntry{{Name: ".", Mode: syscall.S_IFDIR}, {Name: "..", Mode: syscall.S_IFDIR}}
	switch len(n.parts) {
	case 0:
		names, err := n.stores.Identity.UserEmails(ctx, "")
		if err != nil {
			return nil, ioError(err)
		}
		slices.Sort(names)
		for _, name := range slices.Compact(names) {
			if n.visible(name) {
				entries = append(entries, fuse.DirEntry{Name: name, Mode: syscall.S_IFDIR})
			}
		}
	case 1:
		repos, err := n.libraries(ctx, n.parts[0], "")
		if err != nil {
			return nil, ioError(err)
		}
		for _, repo := range repos {
			entries = append(entries, fuse.DirEntry{Name: libraryName(repo), Mode: syscall.S_IFDIR})
		}
	default:
		if e.dir == nil {
			return nil, syscall.ENOTDIR
		}
		for _, d := range e.dir.Entries {
			mode := d.Mode & syscall.S_IFMT
			if validName(d.Name) && (mode == syscall.S_IFDIR || mode == syscall.S_IFREG) {
				entries = append(entries, fuse.DirEntry{Name: d.Name, Mode: mode})
			}
		}
	}
	return fs.NewListDirStream(entries), 0
}

func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&(syscall.O_ACCMODE|syscall.O_TRUNC|syscall.O_CREAT) != syscall.O_RDONLY {
		return nil, 0, syscall.EACCES
	}
	e, errno := n.resolve(ctx)
	if errno != 0 {
		return nil, 0, errno
	}
	if e.file == nil {
		return nil, 0, syscall.EISDIR
	}
	h := &handle{blocks: n.blocks, storeID: e.storeID, file: e.file, attr: e.attr}
	return h, fuse.FOPEN_DIRECT_IO, 0
}
