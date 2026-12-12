package chunking

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
)

func TestContentDefinedBoundaries(t *testing.T) {
	// Generated with common/cdc/rabin-checksum.c (rabin_init(48),
	// rabin_checksum on the first window, then rabin_rolling_checksum).
	data := make([]byte, 26<<20+13)
	x := uint32(3)
	for i := range data {
		x = x*1664525 + 1013904223
		data[i] = byte(x >> 24)
	}
	check := func(input []byte, fixed int64, want ...int) {
		t.Helper()
		var lengths []int
		var offset int
		ids, err := Index(context.Background(), bytes.NewReader(input), int64(len(input)), fixed, func(block []byte) (string, error) {
			if !bytes.Equal(input[offset:offset+len(block)], block) {
				t.Fatalf("data changed at offset %d", offset)
			}
			offset += len(block)
			lengths = append(lengths, len(block))
			return "id", nil
		})
		if err != nil || len(ids) != len(want) || offset != len(input) || !slices.Equal(lengths, want) {
			t.Fatalf("blocks %v, error %v, want %v", lengths, err, want)
		}
	}
	check(data, 0, 6966261, 10485760, 6314967, 3496001)
	check(nil, 0)
	check(data[:minBlock-1], 0, minBlock-1)
	check(data[:minBlock], 0, minBlock)
	check(data[:11], 4, 4, 4, 3)
	clear(data)
	data[minBlock-1] = 0x13
	check(data[:minBlock+1], 0, minBlock, 1)
}

func TestIndexStopsOnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failed := errors.New("write failed")
	writes := 0
	write := func([]byte) (string, error) {
		writes++
		return "", failed
	}
	if _, err := Index(ctx, bytes.NewReader([]byte{1}), 2, 0, write); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short read returned %v", err)
	}
	if _, err := Index(ctx, bytes.NewReader([]byte{1, 2}), 1, 0, write); err == nil {
		t.Fatal("accepted input larger than the expected file size")
	}
	if _, err := Index(ctx, bytes.NewReader([]byte{1, 2}), 2, 1, write); !errors.Is(err, failed) {
		t.Fatalf("write error returned %v", err)
	}
	cancel()
	if _, err := Index(ctx, bytes.NewReader([]byte{1}), 1, 0, write); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled index returned %v", err)
	}
	if writes != 1 {
		t.Fatalf("unexpected writes: %d", writes)
	}
}
