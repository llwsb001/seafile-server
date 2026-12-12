package fsmgr

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"github.com/haiwen/seafile-server/fileserver/utils"
)

const detectObjectVersion = -1
const legacyFileHeaderSize = 12 // 32-bit type, 64-bit file size

// The fileserver reads through store IDs that may be shared by virtual repos.
// The old binary objects have a type prefix distinct from a zlib stream.
func isLegacyObject(version int, data []byte, objectType uint32) bool {
	return version == 0 || (version == detectObjectVersion && len(data) >= 4 &&
		binary.BigEndian.Uint32(data) == objectType)
}

// Legacy objects use the binary layouts in common/fs-mgr.c.
func encodeLegacyFile(file *Seafile) error {
	data := make([]byte, legacyFileHeaderSize+sha1.Size*len(file.BlkIDs))
	binary.BigEndian.PutUint32(data, SeafMetadataTypeFile)
	binary.BigEndian.PutUint64(data[4:], file.FileSize)
	blocks := data[legacyFileHeaderSize:]
	for i, id := range file.BlkIDs {
		if len(id) != 2*sha1.Size {
			return fmt.Errorf("invalid legacy block ID %q", id)
		}
		if _, err := hex.Decode(blocks[i*sha1.Size:], []byte(id)); err != nil {
			return fmt.Errorf("invalid legacy block ID %q: %w", id, err)
		}
	}
	sum := sha1.Sum(blocks)
	file.FileID = hex.EncodeToString(sum[:])
	file.data = data
	return nil
}

func decodeLegacyFile(id string, data []byte) (*Seafile, error) {
	if len(data) < legacyFileHeaderSize || binary.BigEndian.Uint32(data) != SeafMetadataTypeFile ||
		(len(data)-legacyFileHeaderSize)%sha1.Size != 0 {
		return nil, fmt.Errorf("invalid legacy file object %s", id)
	}
	file := &Seafile{
		FileID:   id,
		FileType: SeafMetadataTypeFile,
		FileSize: binary.BigEndian.Uint64(data[4:legacyFileHeaderSize]),
		BlkIDs:   make([]string, 0, (len(data)-legacyFileHeaderSize)/sha1.Size),
	}
	for data = data[legacyFileHeaderSize:]; len(data) > 0; data = data[sha1.Size:] {
		file.BlkIDs = append(file.BlkIDs, hex.EncodeToString(data[:sha1.Size]))
	}
	return file, nil
}

func decodeLegacyDir(id string, data []byte) (*SeafDir, error) {
	const typeSize = 4
	const entryHeaderSize = 48 // 32-bit mode, 40-byte hex ID, 32-bit name length
	if len(data) < typeSize || binary.BigEndian.Uint32(data) != SeafMetadataTypeDir {
		return nil, fmt.Errorf("invalid legacy directory object %s", id)
	}
	dir := &SeafDir{DirID: id, DirType: SeafMetadataTypeDir}
	data = data[typeSize:]
	for len(data) > 0 {
		if len(data) < entryHeaderSize {
			return nil, fmt.Errorf("legacy directory %s has an incomplete entry", id)
		}
		nameLen := binary.BigEndian.Uint32(data[44:entryHeaderSize])
		entryID := string(data[4:44])
		if nameLen == 0 || uint64(nameLen) > uint64(len(data)-entryHeaderSize) || !utils.IsObjectIDValid(entryID) {
			return nil, fmt.Errorf("legacy directory %s has an invalid entry", id)
		}
		entrySize := entryHeaderSize + int(nameLen)
		dir.Entries = append(dir.Entries, &SeafDirent{
			Mode: binary.BigEndian.Uint32(data),
			ID:   entryID,
			Name: string(data[entryHeaderSize:entrySize]),
		})
		data = data[entrySize:]
	}
	return dir, nil
}

func verifyLegacyDirID(dir *SeafDir) error {
	if legacyDirID(dir.Entries) != dir.DirID {
		return fmt.Errorf("object ID %s does not match its contents", dir.DirID)
	}
	return nil
}

func legacyDirID(entries []*SeafDirent) string {
	hash := sha1.New()
	var mode [4]byte
	for _, entry := range entries {
		hash.Write([]byte(entry.ID))
		hash.Write([]byte(entry.Name))
		binary.LittleEndian.PutUint32(mode[:], entry.Mode)
		hash.Write(mode[:])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func encodeLegacyDir(entries []*SeafDirent, out *bytes.Buffer) {
	var value [4]byte
	binary.BigEndian.PutUint32(value[:], SeafMetadataTypeDir)
	out.Write(value[:])
	for _, entry := range entries {
		binary.BigEndian.PutUint32(value[:], entry.Mode)
		out.Write(value[:])
		out.WriteString(entry.ID)
		binary.BigEndian.PutUint32(value[:], uint32(len(entry.Name)))
		out.Write(value[:])
		out.WriteString(entry.Name)
	}
}
