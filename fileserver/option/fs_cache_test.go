package option

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFSCacheCounters(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CACHE_PROVIDER", "")
	for _, tc := range []struct {
		config string
		want   int64
	}{
		{"", 1 << 19},
		{"fs_cache_limit = 1", 1 << 10},
		{"fs_cache_limit = 512", 1 << 16},
		{"fs_cache_limit = 131072", 10_000_000},
		{"fs_cache_counters = 10000000", 10_000_000},
		{"fs_cache_limit = 512\nfs_cache_counters = 4096", 4096},
		{"", 1 << 19}, // Reloading must clear the previous override.
		{"fs_cache_counters = -1", 1 << 19},
		{"fs_cache_counters = 1", 1 << 19},
		{"fs_cache_counters = 10000001", 1 << 19},
		{"fs_cache_counters = invalid", 1 << 19},
	} {
		config := "[fileserver]\n" + tc.config + "\n"
		if err := os.WriteFile(filepath.Join(dir, "seafile.conf"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		LoadFileServerOptions(dir)
		if got := FSCacheCounters(FsCacheLimit); got != tc.want {
			t.Errorf("%q: got %d counters, want %d", tc.config, got, tc.want)
		}
	}
}
