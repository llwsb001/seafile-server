package seaffuse

import (
	"context"
	"sort"
	"sync"
	"syscall"

	"github.com/haiwen/seafile-server/fileserver/fsmgr"
	"github.com/haiwen/seafile-server/fileserver/objstore"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// Each open pins the file object. CDC blocks can have different sizes.
// Extend the offset index only as far as the furthest read, once per block.
type handle struct {
	blocks  *objstore.ObjectStore
	storeID string
	file    *fsmgr.Seafile
	attr    fuse.Attr

	mu   sync.Mutex
	ends []int64
}

func (h *handle) locate(off int64) (id string, start, end int64, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(h.ends) == 0 || h.ends[len(h.ends)-1] <= off {
		i := len(h.ends)
		if i == len(h.file.BlkIDs) {
			return "", 0, 0, false
		}
		var prev int64
		if i > 0 {
			prev = h.ends[i-1]
		}
		size, err := h.blocks.Stat(h.storeID, h.file.BlkIDs[i])
		if err != nil || size <= 0 || size > int64(h.file.FileSize)-prev {
			return "", 0, 0, false
		}
		h.ends = append(h.ends, prev+size)
	}
	i := sort.Search(len(h.ends), func(i int) bool { return h.ends[i] > off })
	if i > 0 {
		start = h.ends[i-1]
	}
	return h.file.BlkIDs[i], start, h.ends[i], true
}

func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if off < 0 {
		return nil, syscall.EINVAL
	}
	if uint64(off) >= h.file.FileSize {
		return fuse.ReadResultData(nil), 0
	}
	dest = dest[:min(int64(len(dest)), int64(h.file.FileSize)-off)]
	for remaining := dest; len(remaining) > 0; {
		if ctx.Err() != nil {
			return nil, syscall.EINTR
		}
		id, start, end, ok := h.locate(off)
		if !ok {
			return nil, syscall.EIO
		}
		chunk := remaining[:min(int64(len(remaining)), end-off)]
		n, err := h.blocks.ReadAt(h.storeID, id, chunk, off-start)
		if err != nil || n != len(chunk) {
			return nil, syscall.EIO
		}
		remaining = remaining[n:]
		off += int64(n)
	}
	return fuse.ReadResultData(dest), 0
}
