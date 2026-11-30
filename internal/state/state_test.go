package state_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/state"
)

func TestKeyMatchesPythonSHA256Format(t *testing.T) {

	wantSum := sha256.Sum256([]byte("https://elab.example.test|experiments|42"))
	want := hex.EncodeToString(wantSum[:])

	if got := state.Key("https://elab.example.test", "experiments", "42"); got != want {
		t.Fatalf("Key = %q, want %q", got, want)
	}
	if got := state.Key("https://elab.example.test///", "experiments", "42"); got != want {
		t.Fatalf("Key with trailing slashes = %q, want %q", got, want)
	}
}

func TestLoadSavePreservesUnknownFieldsAndEmptyPendingRemote(t *testing.T) {

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	base := "https://elab.example.test"
	initial := map[string]any{
		"local_base":     "hello <world>\n",
		"remote_base":    "hello <world>\n",
		"pending_remote": "",
		"working_copy":   "/tmp/exp/report.md",
		"future_field":   map[string]any{"nested": true},
	}

	if err := state.Save(base, "experiments", "7", initial); err != nil {
		t.Fatalf("Save: %v", err)
	}

	p, err := state.Path(base, "experiments", "7")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	wantPath := filepath.Join(home, ".config", "elport", "state", state.Key(base, "experiments", "7"))
	if p != wantPath {
		t.Fatalf("Path = %q, want %q", p, wantPath)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("Stat state file: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("state file perm = %o, want 0600", info.Mode().Perm())
		}
	}

	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var rawDecoded map[string]any
	if err := json.Unmarshal(raw, &rawDecoded); err != nil {
		t.Fatalf("Unmarshal raw: %v", err)
	}
	if _, hasPending := rawDecoded["pending_remote"]; !hasPending {
		t.Fatal("empty pending_remote key was dropped on Save")
	}

	loaded, err := state.Load(base, "experiments", "7")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(loaded, initial) {
		t.Errorf("Load mismatch:\ngot:  %#v\nwant: %#v", loaded, initial)
	}

	missing, err := state.Load(base, "experiments", "999")
	if err != nil || missing != nil {
		t.Errorf("missing state = (%v, %v), want (nil, nil)", missing, err)
	}

	if err := os.WriteFile(p, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt, err := state.Load(base, "experiments", "7")
	if err != nil || corrupt != nil {
		t.Errorf("corrupt state = (%v, %v), want (nil, nil)", corrupt, err)
	}
}

func TestStatePreservesLarge64BitIntegerAndResets0600Perm(t *testing.T) {

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	base := "https://elab.example.test"
	p, err := state.Path(base, "experiments", "88")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"big":9007199254740993}`), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := state.Load(base, "experiments", "88")
	if err != nil || loaded == nil {
		t.Fatalf("Load: (%v, %v)", loaded, err)
	}
	if err := state.Save(base, "experiments", "88", loaded); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"big":9007199254740993}` {
		t.Fatalf("integer precision lost: got %s", raw)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("perm = %o, want 0600", info.Mode().Perm())
		}
	}
}

func TestListEntriesVerifiesIdentityAndSkipsNonStateFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if entries, err := state.ListEntries(); err != nil || entries != nil {
		t.Fatalf("missing dir = (%v, %v), want (nil, nil)", entries, err)
	}

	base := "https://elab.example.test"
	if err := state.Save(base, "experiments", "7", map[string]any{"path": "/w/a.md", "base_url": base, "entity": "experiments", "id": 7}); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(base, "items", "8", map[string]any{"path": "/w/b.md"}); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(base, "items", "9", map[string]any{"path": "/w/c.md", "base_url": base, "entity": "items", "id": 10}); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(base, "items", "11", map[string]any{"path": 5, "base_url": true, "id": "x"}); err != nil {
		t.Fatal(err)
	}
	dir, err := state.Dir(false)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := state.Key(base, "items", "12")
	for name, content := range map[string]string{
		corrupt:                             "{corrupt",
		"." + corrupt + ".tmp":              `{"path":"/w/a.md"}`,
		state.Key(base, "x", "1") + ".lock": "",
		"notakey":                           `{"path":"/w/a.md"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, state.Key(base, "items", "13")), 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := state.LockPath("/w/a.md")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	entries, err := state.ListEntries()
	if err != nil {
		t.Fatalf("ListEntries: %v", err)
	}
	want := map[string]state.Entry{
		state.Key(base, "experiments", "7"): {Path: "/w/a.md", BaseURL: base, Entity: "experiments", ID: 7, Verified: true},
		state.Key(base, "items", "8"):       {Path: "/w/b.md"},
		state.Key(base, "items", "9"):       {Path: "/w/c.md", BaseURL: base, Entity: "items", ID: 10},
		state.Key(base, "items", "11"):      {},
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %#v, want %d", entries, len(want))
	}
	for i, e := range entries {
		key := filepath.Base(e.StatePath)
		if i > 0 && filepath.Base(entries[i-1].StatePath) >= key {
			t.Fatalf("entries not sorted: %#v", entries)
		}
		w, ok := want[key]
		if !ok {
			t.Fatalf("unexpected entry %#v", e)
		}
		w.StatePath = filepath.Join(dir, key)
		if e != w {
			t.Errorf("entry = %#v, want %#v", e, w)
		}
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		p := filepath.Join(dir, state.Key(base, "experiments", "7"))
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(p, 0o600) }()
		if _, err := state.ListEntries(); err == nil {
			t.Fatal("expected unreadable state file to fail ListEntries")
		}
	}
}

func TestLockPathSerializesSamePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	unlock, err := state.LockPath("/w/a.md")
	if err != nil {
		t.Fatal(err)
	}
	other, err := state.LockPath("/w/b.md")
	if err != nil {
		t.Fatal(err)
	}
	other()
	acquired := make(chan struct{})
	go func() {
		second, err := state.LockPath("/w/a.md")
		if err == nil {
			second()
		}
		close(acquired)
	}()
	select {
	case <-acquired:
		t.Fatal("second LockPath acquired while the first was held")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	unlock()
	<-acquired
}
