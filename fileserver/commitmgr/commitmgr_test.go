package commitmgr

import (
	"fmt"
	"testing"
	"time"

	"github.com/haiwen/seafile-server/fileserver/objstore"
)

const (
	commitID = "0401fc662e3bc87a41f299a907c056aaf8322a27"
	rootID   = "6a1608dc2a1248838464e9b194800d35252e2ce3"
	repoID   = "b1f2ad61-9164-418a-a47f-ab805dbd5694"
)

func assertEqual(t *testing.T, a, b interface{}) {
	if a != b {
		t.Errorf("Not Equal.%t,%t", a, b)
	}
}

func TestConcurrentLegacyMergeParents(t *testing.T) {
	dir := t.TempDir()
	const writers = 8
	start := make(chan struct{})
	results := make(chan error, writers)
	commits := make([]*Commit, writers)
	for i := range commits {
		c := NewCanonicalCommit(repoID, commitID, rootID, "owner", "Auto merge by system", 12345)
		c.SecondParentID.SetValid(fmt.Sprintf("%040x", i+1))
		c.NewMerge = 1
		commits[i] = c
		go func() {
			objects := objstore.OpenFilesystem(dir, "commits")
			<-start
			results <- SaveCanonicalToStore(objects, c)
		}()
	}
	close(start)
	for range commits {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	objects := objstore.OpenFilesystem(dir, "commits")
	seen := make(map[string]bool)
	for _, c := range commits {
		if seen[c.CommitID] {
			t.Fatalf("different parents published under %s", c.CommitID)
		}
		seen[c.CommitID] = true
		got, err := LoadFromStore(objects, repoID, c.CommitID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.ParentID.Equal(c.ParentID) || !got.SecondParentID.Equal(c.SecondParentID) || got.Ctime != c.Ctime {
			t.Fatalf("stored merge changed for %s", c.CommitID)
		}
		retry := *c
		retry.Ctime = 12345
		setCanonicalCommitID(&retry)
		if err := SaveCanonicalToStore(objects, &retry); err != nil || retry.CommitID != c.CommitID {
			t.Fatalf("retry of %s yielded %s: %v", c.CommitID, retry.CommitID, err)
		}
	}
}

func TestCommit(t *testing.T) {
	dir := t.TempDir()
	Init(dir, dir+"/seafile-data")
	newCommit := new(Commit)
	newCommit.CommitID = commitID
	newCommit.RepoID = repoID
	newCommit.RootID = rootID
	newCommit.CreatorName = "seafile"
	newCommit.CreatorID = commitID
	newCommit.Desc = "This is a commit"
	newCommit.Ctime = time.Now().Unix()
	newCommit.ParentID.SetValid(commitID)
	newCommit.DeviceName = "Linux"
	err := Save(newCommit)
	if err != nil {
		t.Errorf("Failed to save commit.\n")
	}

	commit, err := Load(repoID, commitID)
	if err != nil {
		t.Errorf("Failed to load commit: %v.\n", err)
	}
	assertEqual(t, commit.CommitID, commitID)
	assertEqual(t, commit.RepoID, repoID)
	assertEqual(t, commit.CreatorName, "seafile")
	assertEqual(t, commit.CreatorID, commitID)
	assertEqual(t, commit.ParentID.String, commitID)
}
