package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/haiwen/seafile-server/fileserver/blockmgr"
	"github.com/haiwen/seafile-server/fileserver/option"
)

func TestChunkingWorkerReusesBufferWithShortTail(t *testing.T) {
	const size, blocks = 64, 6
	oldSize := option.FixedBlockSize
	option.FixedBlockSize = size
	t.Cleanup(func() { option.FixedBlockSize = oldSize })
	dir := t.TempDir()
	path := filepath.Join(dir, "upload")
	data := make([]byte, (blocks-1)*size+3)
	for i := range data {
		data[i] = byte(i / size)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, workers := range []int{1, 3} {
		// Use a fresh store so the parallel case also writes every block.
		store := t.TempDir()
		blockmgr.Init(store, store)
		jobs := make(chan chunkingData, blocks)
		results := make(chan chunkingResult)
		for offset := 0; offset < len(data); offset += size {
			jobs <- chunkingData{repoID: mergeTestRepoID, filePath: path,
				offset: int64(offset), length: int64(min(size, len(data)-offset))}
		}
		close(jobs)
		go createChunkPool(context.Background(), workers, jobs, results)
		seen := make(map[int64]bool)
		for result := range results {
			if result.err != nil || result.idx < 0 || result.idx >= blocks || seen[result.idx] {
				t.Errorf("%d workers: unexpected result %+v", workers, result)
				continue
			}
			seen[result.idx] = true
			start := int(result.idx) * size
			want := data[start:min(start+size, len(data))]
			sum := sha1.Sum(want)
			id := hex.EncodeToString(sum[:])
			var got bytes.Buffer
			err := blockmgr.Read(mergeTestRepoID, id, &got)
			if err != nil || result.blkID != id || !bytes.Equal(got.Bytes(), want) {
				t.Errorf("%d workers: wrong block %d (%s): %v", workers, result.idx, result.blkID, err)
			}
		}
		if len(seen) != blocks {
			t.Errorf("%d workers: got %d blocks, want %d", workers, len(seen), blocks)
		}
	}
}

func BenchmarkFixedBlockIndex(b *testing.B) {
	const size = 8 << 20
	oldSize := option.FixedBlockSize
	option.FixedBlockSize = size
	b.Cleanup(func() { option.FixedBlockSize = oldSize })
	dir := b.TempDir()
	blockmgr.Init(dir, dir)
	path := filepath.Join(dir, "upload")
	if err := os.WriteFile(path, make([]byte, 3*size), 0600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(3 * size)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		jobs := make(chan chunkingData, 3)
		results := make(chan chunkingResult, 3)
		for j := 0; j < 3; j++ {
			jobs <- chunkingData{repoID: mergeTestRepoID, filePath: path, offset: int64(j * size), length: size}
		}
		close(jobs)
		createChunkPool(context.Background(), 1, jobs, results)
		for result := range results {
			if result.err != nil {
				b.Fatal(result.err)
			}
		}
	}
}
