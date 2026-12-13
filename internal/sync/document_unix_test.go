//go:build unix

package sync_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/sync"
	"github.com/youthesame/elport/internal/transclude"
)

func matchWithin(t *testing.T, idx sync.UploadIndex, path string) (transclude.Upload, bool) {
	t.Helper()
	type result struct {
		u  transclude.Upload
		ok bool
	}
	done := make(chan result, 1)
	go func() {
		u, ok := idx.Match(path)
		done <- result{u, ok}
	}()
	select {
	case r := <-done:
		return r.u, r.ok
	case <-time.After(3 * time.Second):
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			_ = f.Close()
		}
		t.Fatal("Match opened the local file more often than needed")
		return transclude.Upload{}, false
	}
}

func TestUploadIndexHashesLocalFileLazilyAndOnce(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fig.png")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	content := []byte("PNGDATA")
	noHash := transclude.Upload{ID: 1, RealName: "fig.png", Extra: map[string]any{"hash_algorithm": "md5", "hash": "abc"}}
	shortHash := transclude.Upload{ID: 2, RealName: "fig.png", Extra: map[string]any{"hash_algorithm": "sha256", "hash": "abc"}}
	otherName := transclude.Upload{ID: 3, RealName: "other.png", Extra: sha256Extra(content)}
	if _, ok := matchWithin(t, sync.IndexUploads([]transclude.Upload{noHash, shortHash, otherName}), fifo); ok {
		t.Fatal("no same-name candidate has a valid server SHA-256; nothing may match")
	}

	mismatch := transclude.Upload{ID: 4, RealName: "fig.png", Extra: sha256Extra([]byte("other"))}
	match := transclude.Upload{ID: 5, RealName: "fig.png", Extra: sha256Extra(content)}
	go func() {
		f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = f.Write(content)
		_ = f.Close()
	}()
	got, ok := matchWithin(t, sync.IndexUploads([]transclude.Upload{noHash, mismatch, match}), fifo)
	if !ok || got.ID != match.ID {
		t.Fatalf("Match = (%d, %v), want id %d after hashing the local file once", got.ID, ok, match.ID)
	}
}
