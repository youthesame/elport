package sync_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/sync"
	"github.com/youthesame/elport/internal/transclude"
)

const trackedBase = "https://e.example"

func setDocID(t *testing.T, docPath string, id any) {
	t.Helper()
	raw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	meta, body, err := frontmatter.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if id == nil {
		meta.Delete("id")
	} else {
		meta.Set("id", id)
	}
	if err := os.WriteFile(docPath, []byte(frontmatter.Render(meta, body)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func push(docPath string, api *writeFakeAPI, cfg *config.Data, opts sync.PushOptions) (string, string, error) {
	var out, errBuf bytes.Buffer
	opts.WorkDir = filepath.Dir(docPath)
	summary, err := sync.Push(context.Background(), docPath, api, cfg, opts, &out, &errBuf)
	return summary, out.String(), err
}

func statePathFor(t *testing.T, entity, id string) string {
	t.Helper()
	p, err := state.Path(trackedBase, entity, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stripIdentity(t *testing.T, entity, id string) {
	t.Helper()
	saved, err := state.Load(trackedBase, entity, id)
	if err != nil || saved == nil {
		t.Fatalf("state missing: %v", err)
	}
	delete(saved, "base_url")
	delete(saved, "entity")
	delete(saved, "id")
	if err := state.Save(trackedBase, entity, id, saved); err != nil {
		t.Fatal(err)
	}
}

func assertIdentity(t *testing.T, entity, id, docPath string) {
	t.Helper()
	saved, err := state.Load(trackedBase, entity, id)
	if err != nil || saved == nil {
		t.Fatalf("state missing: %v", err)
	}
	if saved["base_url"] != trackedBase || saved["entity"] != entity || fmt.Sprint(saved["id"]) != id || saved["path"] != transclude.ResolveNonStrict(docPath) {
		t.Fatalf("state identity/path missing: %#v", saved)
	}
}

func refuseDuplicateCreate(t *testing.T, docPath string, api *writeFakeAPI, want ...string) {
	t.Helper()
	cfg := testConfig()
	before := len(api.calls)
	for _, opts := range []sync.PushOptions{{}, {Force: true}, {DryRun: true}, {Force: true, DryRun: true}} {
		_, _, err := push(docPath, api, cfg, opts)
		if err == nil {
			t.Fatalf("push %+v must refuse an id-less document at a tracked path", opts)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Fatalf("push %+v error %q missing %q", opts, err, w)
			}
		}
	}
	if len(api.calls) != before {
		t.Fatalf("refusal must make no API calls, got %v", api.calls[before:])
	}
}

func TestPushRefusesDuplicateCreateWhenIDStripped(t *testing.T) {
	for _, format := range []string{"markdown", "html"} {
		t.Run(format, func(t *testing.T) {
			setIsolatedHome(t)
			dir := t.TempDir()
			docPath := filepath.Join(dir, "report.md")
			if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("png"), 0o644); err != nil {
				t.Fatal(err)
			}
			header := "---\ntitle: Dup\n"
			if format == "html" {
				header += "format: html\n"
			}
			if err := os.WriteFile(docPath, []byte(header+"---\n\n![f](fig.png)\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			api := newWriteFakeAPI()
			cfg := testConfig()
			resolved := transclude.ResolveNonStrict(docPath)
			other := "https://other.example"
			if err := state.Save(other, "experiments", "5", map[string]any{"path": resolved, "base_url": other, "entity": "experiments", "id": 5}); err != nil {
				t.Fatal(err)
			}

			summary, out, err := push(docPath, api, cfg, sync.PushOptions{})
			if err != nil {
				t.Fatalf("first push: %v", err)
			}
			if !strings.Contains(out, "  created (id: 42 written to report.md)\n") || !strings.HasPrefix(summary, "pushed (created, ") {
				t.Fatalf("first push must report creation, out=%q summary=%q", out, summary)
			}
			assertIdentity(t, "experiments", "42", docPath)
			_, out, err = push(docPath, api, cfg, sync.PushOptions{})
			if err != nil || strings.Contains(out, "created") {
				t.Fatalf("update push must not report creation, out=%q err=%v", out, err)
			}

			setDocID(t, docPath, nil)
			refuseDuplicateCreate(t, docPath, api, "already tracked for experiments/42", "restore 'id: 42'", statePathFor(t, "experiments", "42"))

			setDocID(t, docPath, 42)
			uploadsBefore := len(api.uploaded)
			if _, _, err := push(docPath, api, cfg, sync.PushOptions{}); err != nil {
				t.Fatalf("push after restoring id: %v", err)
			}
			if len(api.created) != 1 || len(api.uploaded) != uploadsBefore {
				t.Fatalf("restoring id must resume the same entity, created=%v uploaded=%v", api.created, api.uploaded)
			}

			stripIdentity(t, "experiments", "42")
			setDocID(t, docPath, nil)
			refuseDuplicateCreate(t, docPath, api, "already tracked by an existing base", "restore 'id:'", statePathFor(t, "experiments", "42"))
			if _, _, err := push(docPath, api, cfg, sync.PushOptions{}); strings.Contains(err.Error(), "experiments/42") || strings.Contains(err.Error(), "id: 42") {
				t.Fatalf("unverified state must not claim an id: %v", err)
			}
			setDocID(t, docPath, 42)
			if _, _, err := push(docPath, api, cfg, sync.PushOptions{}); err != nil {
				t.Fatalf("push upgrading legacy state: %v", err)
			}
			assertIdentity(t, "experiments", "42", docPath)

			setDocID(t, docPath, nil)
			if err := os.Remove(statePathFor(t, "experiments", "42")); err != nil {
				t.Fatal(err)
			}
			if _, _, err := push(docPath, api, cfg, sync.PushOptions{}); err != nil {
				t.Fatalf("push after deleting base: %v", err)
			}
			if len(api.created) != 2 {
				t.Fatalf("deleting the base must allow a new entity, created=%v", api.created)
			}
			if err := os.Remove(statePathFor(t, "experiments", "43")); err != nil {
				t.Fatal(err)
			}
			setDocID(t, docPath, nil)
			if err := state.Save(trackedBase, "items", "7", map[string]any{"path": resolved, "base_url": trackedBase + "/", "entity": "items", "id": 7}); err != nil {
				t.Fatal(err)
			}
			refuseDuplicateCreate(t, docPath, api, "already tracked for items/7", "restore 'id: 7, entity: items'")
		})
	}
}

func TestPullUpgradesLegacyStateIdentity(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: Legacy\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	cfg := testConfig()
	if _, _, err := push(docPath, api, cfg, sync.PushOptions{}); err != nil {
		t.Fatal(err)
	}
	stripIdentity(t, "experiments", "42")
	var out, errBuf bytes.Buffer
	if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
		t.Fatalf("pull: %v", err)
	}
	assertIdentity(t, "experiments", "42", docPath)
}

func TestInterruptedCreateKeepsTrackedPath(t *testing.T) {
	cases := []struct {
		name   string
		header string
		fail   func(*writeFakeAPI)
	}{
		{"html-upload", "format: html\n", func(a *writeFakeAPI) { a.failUploadOnce = true }},
		{"html-first-get", "format: html\n", func(a *writeFakeAPI) { a.failGetOnce = true }},
		{"markdown-provisional", "", func(a *writeFakeAPI) { a.failPatchOnce = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setIsolatedHome(t)
			dir := t.TempDir()
			docPath := filepath.Join(dir, "report.md")
			if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("png"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(docPath, []byte("---\ntitle: Cut\n"+tc.header+"---\n\n![f](fig.png)\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			api := newWriteFakeAPI()
			tc.fail(api)
			if _, _, err := push(docPath, api, testConfig(), sync.PushOptions{}); err == nil {
				t.Fatal("expected interrupted push to fail")
			}
			assertIdentity(t, "experiments", "42", docPath)
			saved, _ := state.Load(trackedBase, "experiments", "42")
			if tc.header != "" {
				if _, hasPP := sync.PendingPublish(saved); sync.HasBase(saved) || sync.IsRegisteredHTML(saved) || hasPP {
					t.Fatalf("interrupted html create must leave sparse state, got %#v", saved)
				}
			} else if saved["pending_create"] != true {
				t.Fatalf("expected pending_create, got %#v", saved)
			}

			setDocID(t, docPath, nil)
			refuseDuplicateCreate(t, docPath, api, "already tracked for experiments/42", "restore 'id: 42'")
			setDocID(t, docPath, 42)
			if _, _, err := push(docPath, api, testConfig(), sync.PushOptions{}); err != nil {
				t.Fatalf("retry push with id: %v", err)
			}
			if len(api.created) != 1 {
				t.Fatalf("retry must not create again, created=%v", api.created)
			}
		})
	}
}
