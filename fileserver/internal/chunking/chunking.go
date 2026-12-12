// Package chunking indexes a stream one block at a time in file order.
package chunking

import (
	"context"
	"errors"
	"io"
)

const (
	minBlock = 6 << 20
	maxBlock = 10 << 20
	mask     = (8 << 20) - 1
	window   = 48
)

// Index uses the C server's content-defined boundaries when fixedSize is zero.
// The write callback must consume the block before returning.
func Index(ctx context.Context, src io.Reader, size, fixedSize int64, write func([]byte) (string, error)) ([]string, error) {
	if size < 0 || fixedSize < 0 {
		return nil, errors.New("invalid input or block size")
	}
	limit := fixedSize
	if limit == 0 {
		limit = maxBlock
	}
	buf := make([]byte, min(size, limit))
	var ids []string
	buffered := 0
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		block := buf[:min(size, limit)]
		if _, err := io.ReadFull(src, block[buffered:]); err != nil {
			return nil, err
		}
		n := len(block)
		if fixedSize == 0 {
			n = boundary(block)
			if int64(n) == size {
				// file_chunk_cdc rejects inputs that grew after the initial stat.
				var extra [1]byte
				if _, err := io.ReadFull(src, extra[:]); err == nil {
					return nil, errors.New("input grew while chunking")
				} else if !errors.Is(err, io.EOF) {
					return nil, err
				}
			}
		}
		id, err := write(block[:n:n])
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
		buffered = copy(buf, block[n:])
		size -= int64(n)
	}
	return ids, nil
}

func boundary(block []byte) int {
	if len(block) <= minBlock {
		return len(block)
	}
	var sum uint32
	for _, b := range block[minBlock-window : minBlock] {
		sum = sum<<8 | uint32(b)
	}
	for end := minBlock; end < len(block); end++ {
		if sum&mask == 0x13 {
			return end
		}
		sum = (sum<<8 | uint32(block[end])) ^ outgoing[block[end-window]]
	}
	return len(block)
}

// common/cdc/rabin-checksum.c returns a 32-bit sum after each append8.
// Shifting that sum cannot reach degree 63, so the only reduction needed
// is the outgoing byte multiplied by x^(8*window) modulo the C polynomial.
var outgoing = func() [256]uint32 {
	const polynomial uint64 = 0xbfe6b8a5bf378d83
	var table [256]uint32
	for b := range table {
		p := uint64(b)
		for range 8 * window {
			p <<= 1
			if p>>63 != 0 {
				p ^= polynomial
			}
		}
		table[b] = uint32(p)
	}
	return table
}()
