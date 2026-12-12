// Implementation of file system storage backend.
package objstore

import (
	"errors"
	"io"
	"os"
	"path"
	"runtime"
	"syscall"
)

type fsBackend struct {
	// Path of the object directory
	objDir  string
	objType string
	tmpDir  string
}

func newFSBackend(seafileDataDir string, objType string) (*fsBackend, error) {
	backend := filesystemAt(seafileDataDir, objType)
	if err := os.MkdirAll(backend.objDir, os.ModePerm); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(backend.tmpDir, os.ModePerm); err != nil {
		return nil, err
	}
	return backend, nil
}

func filesystemAt(dataDir, objType string) *fsBackend {
	return &fsBackend{
		objDir:  path.Join(dataDir, "storage", objType),
		objType: objType,
		tmpDir:  path.Join(dataDir, "tmpfiles"),
	}
}

func (b *fsBackend) read(repoID string, objID string, w io.Writer) error {
	p := path.Join(b.objDir, repoID, objID[:2], objID[2:])
	fd, err := os.Open(p)
	if err != nil {
		return err
	}
	defer fd.Close()

	_, err = io.Copy(w, fd)
	if err != nil {
		return err
	}

	return nil
}

func (b *fsBackend) readAt(repoID, objID string, buf []byte, offset int64) (int, error) {
	fd, err := os.Open(path.Join(b.objDir, repoID, objID[:2], objID[2:]))
	if err != nil {
		return 0, err
	}
	defer fd.Close()
	return fd.ReadAt(buf, offset)
}

func (b *fsBackend) write(repoID string, objID string, r io.Reader, sync, exclusive bool) error {
	parentDir := path.Join(b.objDir, repoID, objID[:2])
	p := path.Join(parentDir, objID[2:])
	err := os.MkdirAll(parentDir, os.ModePerm)
	if err != nil {
		return err
	}

	tmpDir := b.tmpDir
	if exclusive || b.objType != "blocks" {
		tmpDir = parentDir
	} else if err := os.MkdirAll(tmpDir, os.ModePerm); err != nil {
		return err
	}
	tFile, err := os.CreateTemp(tmpDir, objID+".*")
	if err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			os.Remove(tFile.Name())
		}
	}()

	_, err = io.Copy(tFile, r)
	if err != nil {
		tFile.Close()
		return err
	}

	if sync {
		if err := tFile.Sync(); err != nil {
			tFile.Close()
			return err
		}
	}
	err = tFile.Close()
	if err != nil {
		return err
	}

	if exclusive {
		// link publishes the synced inode in a single no-replace operation.
		if err := os.Link(tFile.Name(), p); err != nil {
			return err
		}
		if err := os.Remove(tFile.Name()); err != nil {
			return err
		}
	} else if err := os.Rename(tFile.Name(), p); err != nil {
		return err
	}

	success = true
	if sync {
		return b.syncObjectDirs(parentDir)
	}
	return nil
}

func (b *fsBackend) syncObject(repoID, objID string) error {
	parentDir := path.Join(b.objDir, repoID, objID[:2])
	object, err := os.Open(path.Join(parentDir, objID[2:]))
	if err != nil {
		return err
	}
	defer object.Close()
	if err := object.Sync(); err != nil {
		return err
	}
	return b.syncObjectDirs(parentDir)
}

func (b *fsBackend) syncObjectDirs(parentDir string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	// A new repository or shard can add directory entries at several levels.
	storageDir := path.Dir(b.objDir)
	for _, dirPath := range []string{parentDir, path.Dir(parentDir), b.objDir, storageDir, path.Dir(storageDir)} {
		dir, err := os.Open(dirPath)
		if err != nil {
			return err
		}
		err = dir.Sync()
		dir.Close()
		// Match the C store on filesystems that do not support directory sync.
		if err != nil && !errors.Is(err, syscall.EINVAL) {
			return err
		}
	}
	return nil
}

func (b *fsBackend) exists(repoID string, objID string) (bool, error) {
	path := path.Join(b.objDir, repoID, objID[:2], objID[2:])
	_, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, err
		}
		return true, err
	}
	return true, nil
}

func (b *fsBackend) stat(repoID string, objID string) (int64, error) {
	path := path.Join(b.objDir, repoID, objID[:2], objID[2:])
	fileInfo, err := os.Stat(path)
	if err != nil {
		return -1, err
	}
	return fileInfo.Size(), nil
}
