package commitmgr

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	"github.com/haiwen/seafile-server/fileserver/objstore"
)

// NewCanonicalCommit computes the object ID using the C server's commit format.
func NewCanonicalCommit(repoID, parentID, rootID, creator, description string, timestamp int64) *Commit {
	commit := newCommit(repoID, parentID, rootID, creator, description, timestamp)
	setCanonicalCommitID(commit)
	return commit
}

// NewCanonicalRepairCommit preserves the author ID of the commit being repaired.
func NewCanonicalRepairCommit(repoID, rootID string, parent *Commit, description string, timestamp int64) *Commit {
	commit := newCommit(repoID, parent.CommitID, rootID, parent.CreatorName, description, timestamp)
	commit.CreatorID = parent.CreatorID
	setCanonicalCommitID(commit)
	return commit
}

func setCanonicalCommitID(commit *Commit) {
	hash := sha1.New()
	var root, creatorID [41]byte // The C hash includes the NUL terminator of each fixed ID.
	copy(root[:40], commit.RootID)
	copy(creatorID[:40], commit.CreatorID)
	hash.Write(root[:])
	hash.Write(creatorID[:])
	hash.Write(append([]byte(commit.CreatorName), 0))
	hash.Write(append([]byte(commit.Desc), 0))
	var ctime [8]byte
	binary.BigEndian.PutUint64(ctime[:], uint64(commit.Ctime))
	hash.Write(ctime[:])
	commit.CommitID = hex.EncodeToString(hash.Sum(nil))
}

// SaveCanonicalToStore serializes and flushes a server-generated C format commit.
// For v0 it advances Ctime and CommitID if the ID belongs to another history.
func SaveCanonicalToStore(objects *objstore.ObjectStore, commit *Commit) error {
	// The hash includes creator_name even when empty. An empty category is null
	// in a server-generated commit, and an unencrypted commit omits encrypted.
	object := struct {
		commitObject
		CreatorName  string  `json:"creator_name"`
		RepoCategory *string `json:"repo_category"`
		Encrypted    string  `json:"encrypted,omitempty"`
	}{commitObject: commit.object(), CreatorName: commit.CreatorName}
	if commit.RepoCategory != "" {
		object.RepoCategory = &commit.RepoCategory
	}
	if commit.Encrypted == "true" {
		object.Encrypted = commit.Encrypted
	}
	for {
		payload, err := json.Marshal(object)
		if err != nil {
			return err
		}
		if commit.Version != 0 || !commit.ParentID.Valid {
			return saveIfMissing(objects, commit.RepoID, commit.CommitID, bytes.NewReader(payload), true)
		}
		// v0 directory IDs omit mtime and the C hash omits both parents.
		// Only compare parents after atomically trying to claim the ID.
		err = objects.Create(commit.RepoID, commit.CommitID, bytes.NewReader(payload))
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		old, err := LoadFromStore(objects, commit.RepoID, commit.CommitID)
		if err != nil {
			return err
		}
		if old.ParentID.Equal(commit.ParentID) && old.SecondParentID.Equal(commit.SecondParentID) {
			return objects.Sync(commit.RepoID, commit.CommitID)
		}
		commit.Ctime++
		setCanonicalCommitID(commit)
	}
}
