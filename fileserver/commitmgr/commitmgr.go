// Package commitmgr manages commit objects.
package commitmgr

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/haiwen/seafile-server/fileserver/objstore"
	"github.com/haiwen/seafile-server/fileserver/option"
	"github.com/haiwen/seafile-server/fileserver/utils"
)

// Commit is a commit object
type Commit struct {
	CommitID       string `json:"commit_id"`
	RepoID         string `json:"repo_id"`
	RootID         string `json:"root_id"`
	CreatorName    string `json:"creator_name,omitempty"`
	CreatorID      string `json:"creator"`
	Desc           string `json:"description"`
	Ctime          int64  `json:"ctime"`
	ParentID       String `json:"parent_id"`
	SecondParentID String `json:"second_parent_id"`
	RepoName       string `json:"repo_name"`
	RepoDesc       string `json:"repo_desc"`
	RepoCategory   string `json:"repo_category"`
	DeviceName     string `json:"device_name,omitempty"`
	ClientVersion  string `json:"client_version,omitempty"`
	Encrypted      string `json:"encrypted,omitempty"`
	EncVersion     int    `json:"enc_version,omitempty"`
	Magic          string `json:"magic,omitempty"`
	RandomKey      string `json:"key,omitempty"`
	Salt           string `json:"salt,omitempty"`
	PwdHash        string `json:"pwd_hash,omitempty"`
	PwdHashAlgo    string `json:"pwd_hash_algo,omitempty"`
	PwdHashParams  string `json:"pwd_hash_params,omitempty"`
	NoLocalHistory int    `json:"no_local_history,omitempty"`
	Version        int    `json:"version,omitempty"`
	Conflict       int    `json:"conflict,omitempty"`
	NewMerge       int    `json:"new_merge,omitempty"`
	Repaired       int    `json:"repaired,omitempty"`

	HasPwdHashParams bool `json:"-"`
}

var store *objstore.ObjectStore

// Init initializes commit manager and creates underlying object store.
func Init(seafileConfPath string, seafileDataDir string) {
	store = objstore.New(seafileConfPath, seafileDataDir, "commits")
}

// NewCommit initializes a Commit object.
func NewCommit(repoID, parentID, newRoot, user, desc string) *Commit {
	commit := newCommit(repoID, parentID, newRoot, user, desc, time.Now().Unix())
	commit.CommitID = computeCommitID(commit)
	return commit
}

func newCommit(repoID, parentID, newRoot, user, desc string, timestamp int64) *Commit {
	commit := new(Commit)
	commit.RepoID = repoID
	commit.RootID = newRoot
	commit.Desc = desc
	commit.CreatorName = user
	commit.CreatorID = "0000000000000000000000000000000000000000"
	commit.Ctime = timestamp
	if parentID != "" {
		commit.ParentID.SetValid(parentID)
	}

	return commit
}

func computeCommitID(commit *Commit) string {
	hash := sha1.New()
	hash.Write([]byte(commit.RootID))
	hash.Write([]byte(commit.CreatorID))
	hash.Write([]byte(commit.CreatorName))
	hash.Write([]byte(commit.Desc))
	tmpBuf := make([]byte, 8)
	binary.BigEndian.PutUint64(tmpBuf, uint64(commit.Ctime))
	hash.Write(tmpBuf)

	checkSum := hash.Sum(nil)
	id := hex.EncodeToString(checkSum[:])

	return id
}

// FromData reads from p and converts JSON-encoded data to commit.
func (commit *Commit) FromData(p []byte) error {
	object := commitObject{Commit: commit}
	err := json.Unmarshal(p, &object)
	if err != nil {
		return err
	}
	commit.HasPwdHashParams = object.PwdHashParams != nil
	commit.PwdHashParams = ""
	if commit.HasPwdHashParams {
		commit.PwdHashParams = *object.PwdHashParams
	}

	if !utils.IsObjectIDValid(commit.CommitID) {
		return fmt.Errorf("commit id %s is invalid", commit.CommitID)
	}
	if !utils.IsValidUUID(commit.RepoID) {
		return fmt.Errorf("repo id %s is invalid", commit.RepoID)
	}
	if !utils.IsObjectIDValid(commit.RootID) {
		return fmt.Errorf("root id %s is invalid", commit.RootID)
	}
	if len(commit.CreatorID) != 40 {
		return fmt.Errorf("creator id %s is invalid", commit.CreatorID)
	}
	if commit.ParentID.Valid && !utils.IsObjectIDValid(commit.ParentID.String) {
		return fmt.Errorf("parent id %s is invalid", commit.ParentID.String)
	}
	if commit.SecondParentID.Valid && !utils.IsObjectIDValid(commit.SecondParentID.String) {
		return fmt.Errorf("second parent id %s is invalid", commit.SecondParentID.String)
	}

	return nil
}

// ToData converts commit to JSON-encoded data and writes to w.
func (commit *Commit) ToData(w io.Writer) error {
	jsonstr, err := json.Marshal(commit.object())
	if err != nil {
		return err
	}

	_, err = w.Write(jsonstr)
	if err != nil {
		return err
	}

	return nil
}

type commitObject struct {
	*Commit
	PwdHashParams *string `json:"pwd_hash_params,omitempty"`
}

func (commit *Commit) object() commitObject {
	object := commitObject{Commit: commit}
	if commit.HasPwdHashParams || commit.PwdHashParams != "" {
		// The C reader distinguishes an empty algorithm parameter string
		// from an absent value when deciding if a migration is a no-op.
		object.PwdHashParams = &commit.PwdHashParams
	}
	return object
}

// ReadRaw reads data in binary format from storage backend.
func ReadRaw(repoID string, commitID string, w io.Writer) error {
	err := store.Read(repoID, commitID, w)
	if err != nil {
		return err
	}
	return nil
}

// WriteRaw writes data in binary format to storage backend.
func WriteRaw(repoID string, commitID string, r io.Reader) error {
	return store.Write(repoID, commitID, r, option.UsesGoCore())
}

// Load commit from storage backend.
func Load(repoID string, commitID string) (*Commit, error) {
	return LoadFromStore(store, repoID, commitID)
}

// LoadFromStore reads a commit using the supplied object store.
func LoadFromStore(objects *objstore.ObjectStore, repoID, commitID string) (*Commit, error) {
	var buf bytes.Buffer
	if err := objects.Read(repoID, commitID, &buf); err != nil {
		return nil, err
	}
	commit := new(Commit)
	if err := commit.FromData(buf.Bytes()); err != nil {
		return nil, err
	}

	return commit, nil
}

// Save commit to storage backend.
func Save(commit *Commit) error {
	if option.UsesGoCore() {
		return SaveCanonicalToStore(store, commit)
	}

	var buf bytes.Buffer
	if err := commit.ToData(&buf); err != nil {
		return err
	}
	return SaveRaw(commit.RepoID, commit.CommitID, &buf)
}

// SaveRaw persists a validated client commit without changing its JSON fields.
func SaveRaw(repoID, commitID string, data io.Reader) error {
	return saveIfMissing(store, repoID, commitID, data, option.UsesGoCore())
}

func saveIfMissing(objects *objstore.ObjectStore, repoID, commitID string, data io.Reader, durable bool) error {
	exists, err := objects.Exists(repoID, commitID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if exists {
		if durable {
			// The previous write may have renamed the object before its directory sync failed.
			return objects.Sync(repoID, commitID)
		}
		return nil
	}
	if !durable {
		return objects.Write(repoID, commitID, data, false)
	}
	err = objects.Create(repoID, commitID, data)
	if errors.Is(err, os.ErrExist) {
		// Another writer published between the existence check and creation.
		return objects.Sync(repoID, commitID)
	}
	return err
}

// Exists checks commit if exists.
func Exists(repoID string, commitID string) (bool, error) {
	return store.Exists(repoID, commitID)
}
