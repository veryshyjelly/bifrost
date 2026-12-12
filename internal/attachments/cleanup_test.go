package attachments

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanupRemovesOnlyAbandonedOwnedWork(t *testing.T) {
	a, err := NewAssets(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	asset, err := a.Save(t.Context(), bytes.NewBufferString("frozen"), "file.bin", "application/octet-stream", 1024)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	for _, name := range []string{".codec-old", ".codec-active", "baseline-private"} {
		if err := os.Mkdir(filepath.Join(a.root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".incoming-old", ".incoming-active"} {
		if err := os.WriteFile(filepath.Join(a.root, name), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(a.root, ".codec-symlink")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".codec-old", ".incoming-old", "baseline-private", asset.Hash} {
		if err := os.Chtimes(filepath.Join(a.root, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Cleanup(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".codec-old", ".incoming-old"} {
		if _, err := os.Lstat(filepath.Join(a.root, name)); !os.IsNotExist(err) {
			t.Fatal("abandoned work retained", name, err)
		}
	}
	for _, name := range []string{".codec-active", ".incoming-active", "baseline-private", ".codec-symlink", asset.Hash} {
		if _, err := os.Lstat(filepath.Join(a.root, name)); err != nil {
			t.Fatal("retained object removed", name, err)
		}
	}
	f, err := a.Open(t.Context(), asset)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestExpireDeliveredOnlyRegularHashes(t *testing.T) {
	a, err := NewAssets(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := strings.Repeat("a", 64)
	link := strings.Repeat("b", 64)
	dir := strings.Repeat("c", 64)
	path := func(n string) string { return filepath.Join(a.root, n) }
	for _, name := range []string{file, "keep"} {
		if err := os.WriteFile(path(name), []byte("bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(path("keep"), path(link)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path(dir), 0700); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		n, err := a.ExpireDelivered(t.Context(), []string{file, link, dir, "keep", "../keep"})
		if err != nil || n != want {
			t.Fatalf("removed=%d err=%v", n, err)
		}
	}
	for _, name := range []string{link, dir, "keep"} {
		if _, err := os.Lstat(path(name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSweepResumesAndRestartsAtEnd(t *testing.T) {
	a, err := NewAssets(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < sweepBatch+1; i++ {
		if err := os.WriteFile(filepath.Join(a.root, fmt.Sprintf("%064x", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sweep := a.NewSweep()
	defer sweep.Close()
	for pass := 0; pass < 2; pass++ {
		seen := map[string]bool{}
		for batch := 0; batch < 2; batch++ {
			hashes, more, err := sweep.Next(t.Context(), time.Now())
			if err != nil || more != (batch == 0) || len(hashes) > sweepBatch {
				t.Fatalf("batch %d: more=%v err=%v", batch, more, err)
			}
			for _, hash := range hashes {
				seen[hash] = true
			}
		}
		if len(seen) != sweepBatch+1 {
			t.Fatalf("visited %d files", len(seen))
		}
	}
}
