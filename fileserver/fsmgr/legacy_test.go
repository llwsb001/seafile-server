package fsmgr

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/haiwen/seafile-server/fileserver/objstore"
	"github.com/haiwen/seafile-server/fileserver/option"
)

func TestDecodeLegacyFile(t *testing.T) {
	blockID := strings.Repeat("ab", 20)
	data, err := hex.DecodeString("00000001" + "0000000000000100" + blockID)
	if err != nil {
		t.Fatal(err)
	}
	file, err := decodeLegacyFile(blockID, data)
	if err != nil {
		t.Fatal(err)
	}
	if file.Version != 0 || file.FileSize != 256 || len(file.BlkIDs) != 1 || file.BlkIDs[0] != blockID {
		t.Fatalf("unexpected file: %+v", file)
	}
	if _, err := decodeLegacyFile(blockID, data[:len(data)-1]); err == nil {
		t.Fatal("truncated block reference accepted")
	}
}

func TestDecodeLegacyDir(t *testing.T) {
	data, err := hex.DecodeString("00000003" + "000081a4" + hex.EncodeToString([]byte(EmptySha1)) + "00000001" + "78")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := decodeLegacyDir(EmptySha1, data)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Version != 0 || len(dir.Entries) != 1 {
		t.Fatalf("unexpected directory: %+v", dir)
	}
	entry := dir.Entries[0]
	if entry.Name != "x" || entry.Mode != 0100644 || entry.ID != EmptySha1 {
		t.Fatalf("unexpected dirent: %+v", entry)
	}
	if _, err := decodeLegacyDir(EmptySha1, data[:len(data)-1]); err == nil {
		t.Fatal("truncated entry accepted")
	}
}

func TestSQLiteFileserverReadsLegacyFSObjects(t *testing.T) {
	previousStore, previousType := store, option.DBType
	store, option.DBType = objstore.OpenFilesystem(t.TempDir(), "fs"), "sqlite"
	t.Cleanup(func() {
		store, option.DBType = previousStore, previousType
	})

	const repoID = "4594277f-b542-4ea1-9c22-bcf2d59d4e3c"
	fileID, blockID, dirID := strings.Repeat("ab", 20), strings.Repeat("cd", 20), strings.Repeat("ef", 20)
	objects := map[string]string{
		fileID: "00000001" + "0000000000000100" + blockID,
		dirID:  "00000003" + "000081a4" + hex.EncodeToString([]byte(fileID)) + "00000001" + "78",
	}
	for id, encoded := range objects {
		data, err := hex.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Write(repoID, id, bytes.NewReader(data), false); err != nil {
			t.Fatal(err)
		}
	}

	entry, err := GetDirentByPath(repoID, dirID, "/x")
	if err != nil || entry.ID != fileID {
		t.Fatalf("legacy path lookup failed: %v", err)
	}
	file, err := GetSeafile(repoID, entry.ID)
	if err != nil || file.Version != 0 || file.FileSize != 256 || len(file.BlkIDs) != 1 || file.BlkIDs[0] != blockID {
		t.Fatalf("legacy file read failed: %+v, %v", file, err)
	}
}

func TestLegacyObjectEncoding(t *testing.T) {
	previousStore := store
	store = objstore.OpenFilesystem(t.TempDir(), "fs")
	t.Cleanup(func() { store = previousStore })
	const repoID = "4594277f-b542-4ea1-9c22-bcf2d59d4e3c"
	blocks := []string{strings.Repeat("cd", 20), strings.Repeat("ab", 20)}
	const fileID = "5fe6170e99e50870de2857d58a4921b3b0346139"
	const dirID = "105acc23c27af55a39d2a781f4cfc9d4d0da43cc"
	file, err := NewSeafile(0, 1<<32+256, blocks)
	if err != nil || file.FileID != fileID {
		t.Fatalf("file: %+v, %v", file, err)
	}
	if err := SaveSeafile(repoID, file); err != nil {
		t.Fatal(err)
	}
	dir, err := NewSeafdir(0, []*SeafDirent{
		NewDirent(fileID, "中文", 0100644, 12, "ignored", 256),
		NewDirent("", "a", 0040000, 10, "", 0),
	})
	if err != nil || dir.DirID != dirID {
		t.Fatalf("directory: %+v, %v", dir, err)
	}
	if err := SaveSeafdir(repoID, dir); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		fileID: "000000010000000100000100" + strings.Join(blocks, ""),
		dirID: "00000003000081a4" + hex.EncodeToString([]byte(fileID)) + "00000006e4b8ade69687" +
			"00004000" + hex.EncodeToString([]byte(EmptySha1)) + "0000000161",
	} {
		var data bytes.Buffer
		if err := ReadRaw(repoID, id, &data); err != nil || hex.EncodeToString(data.Bytes()) != want {
			t.Fatalf("object %s: %x, %v", id, data.Bytes(), err)
		}
	}
	if _, err := ReadVerifiedSeafile(store, repoID, fileID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadVerifiedSeafdir(store, repoID, dirID, 0); err != nil {
		t.Fatal(err)
	}
	if counts, err := ReadFileCountInfo(store, repoID, dirID, 0); err != nil || *counts != (FileCountInfo{FileCount: 1, DirCount: 1, Size: 1<<32 + 256}) {
		t.Fatalf("wrong v0 counts: %+v, %v", counts, err)
	}
	for _, id := range []string{"1", strings.Repeat("gg", 20)} {
		if _, err := NewSeafile(0, 1, []string{id}); err == nil {
			t.Fatalf("accepted block ID %q", id)
		}
	}
	emptyFile, _ := NewSeafile(0, 0, nil)
	emptyDir, _ := NewSeafdir(0, nil)
	if emptyFile.FileID != EmptySha1 || emptyDir.DirID != EmptySha1 {
		t.Fatal("unexpected empty object IDs")
	}
}
