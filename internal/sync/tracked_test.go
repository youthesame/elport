package sync_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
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
	var out, errBuf bytes.Buffer
	if _, err := sync.Status(context.Background(), docPath, api, cfg, "", &out, &errBuf); err == nil || !strings.Contains(err.Error(), "already tracked") {
		t.Fatalf("status must refuse an id-less document at a tracked path, got %v", err)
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
			refuseDuplicateCreate(t, docPath, api, "already tracked by an existing entity", "restore 'id:'", statePathFor(t, "experiments", "42"))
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

func TestPushTrackedPathAcrossServersAndIdentityChecks(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	resolved := transclude.ResolveNonStrict(docPath)
	if err := os.WriteFile(docPath, []byte("---\ntitle: Multi\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	other := "https://other.example"
	if err := state.Save(other, "experiments", "5", map[string]any{"path": resolved, "base_url": other, "entity": "experiments", "id": 5}); err != nil {
		t.Fatal(err)
	}
	sub := trackedBase + "/sub"
	if err := state.Save(sub, "experiments", "6", map[string]any{"path": resolved, "base_url": sub, "entity": "experiments", "id": 6}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := push(docPath, api, testConfig(), sync.PushOptions{}); err != nil || len(api.created) != 1 {
		t.Fatalf("verified state for another server or path must not block this server: err=%v created=%v", err, api.created)
	}
	if err := os.Remove(statePathFor(t, "experiments", "42")); err != nil {
		t.Fatal(err)
	}
	setDocID(t, docPath, nil)

	portBase := "https://E.EXAMPLE:443/"
	if err := state.Save(portBase, "experiments", "12", map[string]any{"path": resolved, "base_url": portBase, "entity": "experiments", "id": 12}); err != nil {
		t.Fatal(err)
	}
	refuseDuplicateCreate(t, docPath, api, "already tracked for experiments/12", "restore 'id: 12' in front matter with base_url https://E.EXAMPLE:443")
	p12, err := state.Path(portBase, "experiments", "12")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p12); err != nil {
		t.Fatal(err)
	}

	if err := state.Save(trackedBase, "items", "7", map[string]any{"path": resolved, "base_url": trackedBase + "/", "entity": "items", "id": 7}); err != nil {
		t.Fatal(err)
	}
	refuseDuplicateCreate(t, docPath, api, "already tracked for items/7", "restore 'id: 7, entity: items'")

	if err := os.Remove(statePathFor(t, "items", "7")); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(trackedBase, "experiments", "9", map[string]any{"path": resolved, "base_url": trackedBase, "entity": "experiments", "id": 99}); err != nil {
		t.Fatal(err)
	}
	refuseDuplicateCreate(t, docPath, api, "already tracked by an existing entity")

	if err := state.Save(trackedBase, "experiments", "8", map[string]any{"path": resolved, "base_url": trackedBase, "entity": "experiments", "id": 8}); err != nil {
		t.Fatal(err)
	}
	p8, p9 := statePathFor(t, "experiments", "8"), statePathFor(t, "experiments", "9")
	first, second, labels := p8, p9, "experiments/8, unknown entity"
	if p9 < p8 {
		first, second, labels = p9, p8, "unknown entity, experiments/8"
	}
	refuseDuplicateCreate(t, docPath, api, "tracked by 2 entities ("+labels+")", "delete their bases", first+", "+second)
}

func runConcurrentCreates(t *testing.T, firstPath, secondPath string) (*writeFakeAPI, error) {
	t.Helper()
	api := newWriteFakeAPI()
	cfg := testConfig()
	inCreate := make(chan struct{})
	release := make(chan struct{})
	var createCalls int
	var createMu gosync.Mutex
	var contendOnce gosync.Once
	api.onCreate = func() {
		createMu.Lock()
		createCalls++
		n := createCalls
		createMu.Unlock()
		if n == 1 {
			close(inCreate)
			<-release
			return
		}
		contendOnce.Do(func() { close(release) })
	}
	restore := state.OnLockContendForTest(func() {
		contendOnce.Do(func() { close(release) })
	})
	defer restore()

	firstDone := make(chan error, 1)
	go func() {
		_, _, err := push(firstPath, api, cfg, sync.PushOptions{})
		firstDone <- err
	}()
	select {
	case <-inCreate:
	case err := <-firstDone:
		t.Fatalf("first push finished before Create: %v", err)
	}
	_, _, secondErr := push(secondPath, api, cfg, sync.PushOptions{})
	if err := <-firstDone; err != nil {
		t.Fatalf("first push: %v", err)
	}
	return api, secondErr
}

func TestConcurrentIDLessPushCreatesOnce(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: Race\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	api, secondErr := runConcurrentCreates(t, docPath, docPath)
	if secondErr == nil || !strings.Contains(secondErr.Error(), "local document changed before creation") {
		t.Fatalf("second push must refuse, got %v", secondErr)
	}
	if len(api.created) != 1 {
		t.Fatalf("expected exactly 1 create, got %v", api.created)
	}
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
				var so, se bytes.Buffer
				if _, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &so, &se); err != nil {
					t.Fatalf("status on sparse html state: %v", err)
				}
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

func TestCaseInsensitivePathGuardAndLock(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	lowerPath := filepath.Join(dir, "report.md")
	upperPath := filepath.Join(dir, "REPORT.md")
	if err := os.WriteFile(lowerPath, []byte("---\ntitle: Case\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lInfo, lErr := os.Stat(lowerPath)
	uInfo, uErr := os.Stat(upperPath)
	if lErr != nil || uErr != nil || !os.SameFile(lInfo, uInfo) {
		t.Skip("filesystem is case-sensitive")
	}

	api, secondErr := runConcurrentCreates(t, lowerPath, upperPath)
	if secondErr == nil {
		t.Fatal("concurrent push via upper-case spelling must refuse")
	}
	if len(api.created) != 1 {
		t.Fatalf("expected exactly 1 create across case aliases, got %v", api.created)
	}

	setDocID(t, lowerPath, nil)
	refuseDuplicateCreate(t, upperPath, api, "already tracked for experiments/42", "restore 'id: 42'")
}

func TestUnicodeNormalizationPathGuardAndLock(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	nfcPath := filepath.Join(dir, "caf\u00e9.md")
	nfdPath := filepath.Join(dir, "cafe\u0301.md")
	if err := os.WriteFile(nfcPath, []byte("---\ntitle: Cafe\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cInfo, cErr := os.Stat(nfcPath)
	dInfo, dErr := os.Stat(nfdPath)
	if cErr != nil || dErr != nil || !os.SameFile(cInfo, dInfo) {
		t.Skip("filesystem distinguishes NFC and NFD names")
	}

	api, secondErr := runConcurrentCreates(t, nfcPath, nfdPath)
	if secondErr == nil {
		t.Fatal("concurrent push via NFD spelling must refuse")
	}
	if len(api.created) != 1 {
		t.Fatalf("expected exactly 1 create across NFC/NFD aliases, got %v", api.created)
	}

	setDocID(t, nfcPath, nil)
	refuseDuplicateCreate(t, nfdPath, api, "already tracked for experiments/42", "restore 'id: 42'")
}

func TestCheckWorkingCopyStillRefusesHardLink(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	origPath := filepath.Join(dir, "report.md")
	linkPath := filepath.Join(dir, "alias.md")
	if err := os.WriteFile(origPath, []byte("---\nid: 42\nentity: experiments\nprofile: test\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(origPath, linkPath); err != nil {
		t.Skipf("hard links unsupported: %v", err)
	}
	saved := map[string]any{"path": transclude.ResolveNonStrict(origPath)}
	if err := sync.CheckWorkingCopy(saved, linkPath, "experiments", 42); err == nil {
		t.Fatal("CheckWorkingCopy must refuse a distinct hard-link path")
	}
	upperPath := filepath.Join(dir, "REPORT.md")
	if _, err := os.Lstat(upperPath); os.IsNotExist(err) {
		if err := os.Link(origPath, upperPath); err == nil {
			if err := sync.CheckWorkingCopy(saved, upperPath, "experiments", 42); err == nil {
				t.Fatal("CheckWorkingCopy must refuse a case-differing hard link on case-sensitive filesystems")
			}
		}
	}
}

func TestStatusUnconfiguredStillCatchesTrackedPath(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: Offline\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyCfg := &config.Data{Raw: map[string]any{}}
	var out, errBuf bytes.Buffer
	summary, err := sync.Status(context.Background(), docPath, nil, emptyCfg, "", &out, &errBuf)
	if err != nil || summary != "not pushed yet" {
		t.Fatalf("untracked doc status without profile = (%q, %v), want (not pushed yet, nil)", summary, err)
	}

	api := newWriteFakeAPI()
	if _, _, err := push(docPath, api, testConfig(), sync.PushOptions{}); err != nil {
		t.Fatal(err)
	}
	setDocID(t, docPath, nil)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Status(context.Background(), docPath, nil, emptyCfg, "", &out, &errBuf); err == nil || !strings.Contains(err.Error(), "already tracked for experiments/42") {
		t.Fatalf("tracked doc status without profile must refuse, got %v", err)
	}
}
