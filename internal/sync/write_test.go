package sync_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/sync"
)

type writeFakeAPI struct {
	me         map[string]any
	info       map[string]any
	entities   map[string]map[string]any
	getQueue   []map[string]any
	uploads    map[string][]map[string]any
	downloads  map[int][]byte
	categories map[string][]map[string]any
	statuses   map[string][]map[string]any

	calls             []string
	created           [][2]string
	createdCTs        []int
	patches           []map[string]any
	uploaded          []string
	attempted         []string
	addedTags         []string
	addedLinks        [][4]string
	nextID            int
	nextUploadID      int
	createContentType int

	patchTransform func(payload map[string]any) map[string]any
	onGet          func(entity string, eid int)
	onCreate       func()
	onUpload       func(entity string, eid int, name string)
	failGetOnce    bool
	getErr         error
	failUploadOnce bool
	failPatchOnce  bool
	failVerifyOnce bool
}

func newWriteFakeAPI() *writeFakeAPI {
	return &writeFakeAPI{
		me:           map[string]any{"userid": json.Number("1"), "team": json.Number("7")},
		info:         map[string]any{"elabftw_version": "5.1.0"},
		entities:     map[string]map[string]any{},
		uploads:      map[string][]map[string]any{},
		downloads:    map[int][]byte{},
		categories:   map[string][]map[string]any{},
		statuses:     map[string][]map[string]any{},
		nextID:       42,
		nextUploadID: 100,
	}
}

func (f *writeFakeAPI) Me(context.Context) (map[string]any, error) {
	f.calls = append(f.calls, "me")
	return f.me, nil
}

func (f *writeFakeAPI) Info(context.Context) (map[string]any, error) {
	f.calls = append(f.calls, "info")
	return f.info, nil
}

func (f *writeFakeAPI) Get(_ context.Context, entity string, eid int) (map[string]any, error) {
	f.calls = append(f.calls, fmt.Sprintf("get:%s/%d", entity, eid))
	if f.onGet != nil {
		f.onGet(entity, eid)
	}
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.failGetOnce {
		f.failGetOnce = false
		return nil, errors.New("get failed")
	}
	if len(f.getQueue) > 0 {
		doc := f.getQueue[0]
		f.getQueue = f.getQueue[1:]
		return doc, nil
	}
	if doc, ok := f.entities[fmt.Sprintf("%s/%d", entity, eid)]; ok {
		return doc, nil
	}
	return map[string]any{"body": "", "content_type": 2, "userid": json.Number("1"), "team": json.Number("7")}, nil
}

func (f *writeFakeAPI) Create(_ context.Context, entity, title string, contentType int) (map[string]any, error) {
	f.calls = append(f.calls, "create")
	f.created = append(f.created, [2]string{entity, title})
	f.createdCTs = append(f.createdCTs, contentType)
	if f.onCreate != nil {
		f.onCreate()
	}
	id := f.nextID
	f.nextID++
	ct := f.createContentType
	if ct == 0 {
		ct = contentType
	}
	if ct == 0 {
		ct = 1
	}
	f.entities[fmt.Sprintf("%s/%d", entity, id)] = map[string]any{
		"id":           json.Number(fmt.Sprintf("%d", id)),
		"title":        title,
		"body":         "",
		"content_type": ct,
		"userid":       f.me["userid"],
		"team":         json.Number("7"),
	}
	return map[string]any{"id": json.Number(fmt.Sprintf("%d", id))}, nil
}

func (f *writeFakeAPI) Patch(_ context.Context, entity string, eid int, payload map[string]any) (map[string]any, error) {
	f.calls = append(f.calls, "patch")
	cp := map[string]any{}
	for k, v := range payload {
		cp[k] = v
	}
	f.patches = append(f.patches, cp)
	if f.failPatchOnce {
		f.failPatchOnce = false
		return nil, errors.New("patch failed")
	}
	key := fmt.Sprintf("%s/%d", entity, eid)
	doc := f.entities[key]
	if doc == nil {
		doc = map[string]any{"userid": json.Number("1"), "team": json.Number("7")}
		f.entities[key] = doc
	}
	for k, v := range payload {
		doc[k] = v
	}
	if f.patchTransform != nil {
		doc = f.patchTransform(doc)
		f.entities[key] = doc
	}
	if f.failVerifyOnce {
		f.failVerifyOnce = false
		return nil, errors.New("verify failed")
	}
	return doc, nil
}

func (f *writeFakeAPI) Uploads(_ context.Context, entity string, eid int) ([]map[string]any, error) {
	f.calls = append(f.calls, "uploads")
	return f.uploads[fmt.Sprintf("%s/%d", entity, eid)], nil
}

func (f *writeFakeAPI) Comments(context.Context, string, int) ([]map[string]any, error) {
	f.calls = append(f.calls, "comments")
	return nil, nil
}

func (f *writeFakeAPI) Upload(_ context.Context, entity string, eid int, approved plan.ApprovedUploadPath) (map[string]any, error) {
	f.calls = append(f.calls, "upload")
	if !approved.Valid() {
		return nil, errors.New("invalid approved upload path")
	}
	f.attempted = append(f.attempted, filepath.Base(approved.Path()))
	if f.failUploadOnce {
		f.failUploadOnce = false
		return nil, errors.New("upload failed")
	}
	raw, err := os.ReadFile(approved.Path())
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	uid := f.nextUploadID
	f.nextUploadID++
	name := filepath.Base(approved.Path())
	f.uploaded = append(f.uploaded, name)
	entry := map[string]any{
		"id":             json.Number(fmt.Sprintf("%d", uid)),
		"real_name":      name,
		"long_name":      fmt.Sprintf("ab/%d-%s", uid, name),
		"storage":        1,
		"hash_algorithm": "sha256",
		"hash":           hex.EncodeToString(sum[:]),
	}
	key := fmt.Sprintf("%s/%d", entity, eid)
	f.uploads[key] = append(f.uploads[key], entry)
	f.downloads[uid] = raw
	if f.onUpload != nil {
		f.onUpload(entity, eid, name)
	}

	return map[string]any{"id": json.Number(fmt.Sprintf("%d", uid))}, nil
}

func (f *writeFakeAPI) Download(_ context.Context, _ string, _ int, uid int) ([]byte, error) {
	f.calls = append(f.calls, "download")
	return f.downloads[uid], nil
}

func (f *writeFakeAPI) AddTag(_ context.Context, _ string, _ int, tag string) error {
	f.calls = append(f.calls, "add_tag")
	f.addedTags = append(f.addedTags, tag)
	return nil
}

func (f *writeFakeAPI) AddLink(_ context.Context, entity string, eid int, targetEntity string, targetID int) error {
	f.calls = append(f.calls, "add_link")
	f.addedLinks = append(f.addedLinks, [4]string{entity, fmt.Sprintf("%d", eid), targetEntity, fmt.Sprintf("%d", targetID)})
	return nil
}

func (f *writeFakeAPI) AddComment(context.Context, string, int, string) error {
	f.calls = append(f.calls, "add_comment")
	return nil
}

func (f *writeFakeAPI) Categories(_ context.Context, _ any, entity string) ([]map[string]any, error) {
	f.calls = append(f.calls, "categories")
	return f.categories[entity], nil
}

func (f *writeFakeAPI) Statuses(_ context.Context, _ any, entity string) ([]map[string]any, error) {
	f.calls = append(f.calls, "statuses")
	return f.statuses[entity], nil
}

func (f *writeFakeAPI) callCountsSince(start int) map[string]int {
	counts := map[string]int{}
	for _, c := range f.calls[start:] {
		kind := c
		if i := strings.IndexByte(c, ':'); i >= 0 {
			kind = c[:i]
		}
		counts[kind]++
	}
	return counts
}

func testConfig() *config.Data {
	return &config.Data{
		Raw: map[string]any{
			"default_profile": "test",
			"profiles": map[string]any{
				"test": map[string]any{
					"base_url":   "https://e.example",
					"verify_ssl": true,
				},
			},
		},
		UserProfiles: map[string]bool{"test": true},
	}
}

func setIsolatedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestSidecarPathMatchesPythonStem(t *testing.T) {
	cases := []struct {
		in     string
		remote string
		base   string
	}{
		{"report.md", "report.remote.md", "report.base.md"},
		{filepath.Join("dir", "a.b.md"), filepath.Join("dir", "a.b.remote.md"), filepath.Join("dir", "a.b.base.md")},
		{"plain", "plain.remote.md", "plain.base.md"},
		{".hidden", ".hidden.remote.md", ".hidden.base.md"},
		{".hidden.md", ".hidden.remote.md", ".hidden.base.md"},
	}
	for _, tc := range cases {
		if got := sync.SidecarPath(tc.in); got != tc.remote {
			t.Errorf("SidecarPath(%q) = %q, want %q", tc.in, got, tc.remote)
		}
		if got := sync.BaseSidecarPath(tc.in); got != tc.base {
			t.Errorf("BaseSidecarPath(%q) = %q, want %q", tc.in, got, tc.base)
		}
	}
}

func TestPushCreateUploadReuseAndSameFormBase(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docPath, []byte("---\ntitle: Demo\nformat: markdown\ntags:\n- alpha\n---\n\nSee ![fig](fig.png)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()

	api.patchTransform = func(doc map[string]any) map[string]any {
		doc["body"] = doc["body"].(string) + "\n<!-- server normalized -->"
		doc["content_type"] = 2
		return doc
	}

	var out, errBuf bytes.Buffer
	summary, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	if err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if !strings.Contains(summary, "1 new upload(s)") {
		t.Fatalf("unexpected summary: %q", summary)
	}
	if len(api.uploaded) != 1 || api.uploaded[0] != "fig.png" {
		t.Fatalf("uploaded = %v, want [fig.png]", api.uploaded)
	}
	if len(api.addedTags) != 1 || api.addedTags[0] != "alpha" {
		t.Fatalf("addedTags = %v, want [alpha]", api.addedTags)
	}

	doc, err := sync.ReadDocument(docPath, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !doc.HasID || doc.ID != 42 {
		t.Fatalf("expected id=42, got %+v", doc)
	}
	if string(doc.Body) != "See ![fig](fig.png)\n" {
		t.Fatalf("local body was mutated: %q", doc.Body)
	}

	saved, err := state.Load("https://e.example", "experiments", "42")
	if err != nil || saved == nil {
		t.Fatalf("state missing: %v", err)
	}
	if !strings.Contains(saved["remote_base"].(string), "server normalized") {
		t.Fatalf("remote_base did not capture server-normalized response: %q", saved["remote_base"])
	}
	if saved["local_base"].(string) != "See ![fig](fig.png)\n" {
		t.Fatalf("local_base mismatch: %q", saved["local_base"])
	}

	api.patches = nil
	api.uploaded = nil
	out.Reset()
	summary2, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	if err != nil {
		t.Fatalf("second Push failed: %v", err)
	}
	if len(api.uploaded) != 0 {
		t.Fatalf("expected upload reuse, got new uploads: %v", api.uploaded)
	}
	if len(api.patches) != 0 {
		t.Fatalf("expected unchanged push to skip PATCH, got %d patches", len(api.patches))
	}
	if summary2 != "pushed (body unchanged)" {
		t.Fatalf("unexpected second summary: %q", summary2)
	}
}

func TestPushResumesAfterInterruptedCreate(t *testing.T) {
	for _, stage := range []string{"upload", "patch", "verify"} {
		t.Run(stage, func(t *testing.T) {
			setIsolatedHome(t)
			dir := t.TempDir()
			docPath := filepath.Join(dir, "report.md")
			if err := os.WriteFile(filepath.Join(dir, "data.csv"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(docPath, []byte("---\ntitle: Resume\n---\n\n[d](data.csv)\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			api := newWriteFakeAPI()
			switch stage {
			case "upload":
				api.failUploadOnce = true
			case "patch":
				api.failPatchOnce = true
			case "verify":
				api.failVerifyOnce = true
			}

			var out, errBuf bytes.Buffer
			_, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
			if err == nil {
				t.Fatalf("expected failure at %s", stage)
			}
			saved, _ := state.Load("https://e.example", "experiments", "42")
			if saved == nil || saved["pending_create"] != true {
				t.Fatalf("expected pending_create=true, got %v", saved)
			}

			out.Reset()
			errBuf.Reset()
			if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
				t.Fatalf("resume Push failed: %v", err)
			}
			if len(api.created) != 1 {
				t.Fatalf("expected 1 create total, got %d", len(api.created))
			}
			saved, _ = state.Load("https://e.example", "experiments", "42")
			if _, stillPending := saved["pending_create"]; stillPending {
				t.Fatalf("pending_create should be cleared after resume: %v", saved)
			}
			if stage == "verify" && !strings.Contains(errBuf.String(), "resuming an interrupted creation") {
				t.Fatalf("expected resume warning when remote body is non-empty, stderr=%q", errBuf.String())
			}
		})
	}
}

func TestPushRefusesLockEvenWithForceAndRefusesHTML(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 1\nentity: experiments\nprofile: test\n---\n\nlocal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "1", map[string]any{
		"remote_base":  "old",
		"local_base":   "old",
		"content_type": 2,
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/1"] = map[string]any{"body": "old", "content_type": 2, "locked": 1}
	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("expected lock refusal even with --force, got: %v", err)
	}

	api.entities["experiments/1"] = map[string]any{"body": "<p>rich text</p>", "content_type": 1}
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "mode mismatch") {
		t.Fatalf("expected mode mismatch refusal, got: %v", err)
	}
}

func TestPushPermissionsWideningAndNarrowingOrder(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docPath, []byte("---\nid: 5\nentity: experiments\nprofile: test\nread: owner\nwrite: account\n---\n\n[a](a.txt)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "5", map[string]any{
		"remote_base": "old",
		"local_base":  "old",
		"meta_base":   map[string]any{"read": "team", "write": "team"},
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/5"] = map[string]any{
		"body":          "old",
		"content_type":  2,
		"userid":        json.Number("1"),
		"team":          json.Number("7"),
		"canread_base":  30,
		"canwrite_base": 30,
		"canread":       `{"base":30,"teams":[2],"users":[],"teamgroups":[]}`,
	}

	var out, errBuf bytes.Buffer

	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "permission widening requires confirmation") {
		t.Fatalf("expected widening confirmation error, got: %v", err)
	}
	if len(api.patches) != 0 || len(api.uploaded) != 0 {
		t.Fatalf("expected no writes before confirmation, patches=%d uploaded=%d", len(api.patches), len(api.uploaded))
	}

	var asked string
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{
		WorkDir: dir,
		Confirm: func(_ context.Context, q string) (bool, error) {
			asked = q
			return false, nil
		},
	}, &out, &errBuf); err == nil || err.Error() != "permission widening cancelled" {
		t.Fatalf("expected cancellation error, got: %v", err)
	}
	if !strings.Contains(asked, "write → account") || len(api.patches) != 0 {
		t.Fatalf("unexpected confirm state: asked=%q patches=%d", asked, len(api.patches))
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	confirmCalled := false
	if _, err := sync.Push(canceledCtx, docPath, api, testConfig(), sync.PushOptions{
		WorkDir: dir,
		Confirm: func(context.Context, string) (bool, error) {
			confirmCalled = true
			return true, nil
		},
	}, &out, &errBuf); !errors.Is(err, context.Canceled) || confirmCalled {
		t.Fatalf("canceled context must fail before calling Confirm: err=%v called=%v", err, confirmCalled)
	}

	api.calls = nil
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{
		WorkDir: dir,
		Confirm: func(context.Context, string) (bool, error) { return true, nil },
	}, &out, &errBuf); err != nil {
		t.Fatalf("Push with Confirm acceptance failed: %v", err)
	}
	firstPatch, firstUpload := -1, -1
	for i, c := range api.calls {
		if c == "patch" && firstPatch < 0 {
			firstPatch = i
		}
		if c == "upload" && firstUpload < 0 {
			firstUpload = i
		}
	}
	if firstPatch < 0 || firstUpload < 0 || firstPatch >= firstUpload {
		t.Fatalf("expected narrowing patch before upload, calls=%v", api.calls)
	}
	if !strings.Contains(errBuf.String(), "individual grants remain") {
		t.Fatalf("expected individual grants warning, stderr=%q", errBuf.String())
	}
}

func TestPushDocumentLinksAndRemoteLinkedExclusion(t *testing.T) {
	home := setIsolatedHome(t)
	cfgDir := filepath.Join(home, ".config", "elport")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("default_profile = \"test\"\n\n[profiles.test]\nbase_url = \"https://e.example\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	otherPath := filepath.Join(dir, "other.md")
	if err := os.WriteFile(otherPath, []byte("---\nid: 12\nentity: items\nprofile: test\n---\n\nother\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.csv"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 13\nentity: experiments\nprofile: test\n---\n\n[o](other.md) [s](secret.csv)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := state.Save("https://e.example", "experiments", "13", map[string]any{
		"remote_base": "[s](secret.csv)",
		"local_base":  "old",
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/13"] = map[string]any{"body": "[s](secret.csv)", "content_type": 2, "userid": 1, "team": 7}

	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	if len(api.uploaded) != 0 {
		t.Fatalf("remote-linked file was uploaded: %v", api.uploaded)
	}
	if !strings.Contains(errBuf.String(), "linked from the remote body") {
		t.Fatalf("expected remote-linked warning, stderr=%q", errBuf.String())
	}
	sentBody := api.patches[0]["body"].(string)
	if !strings.Contains(sentBody, "https://e.example/database.php?mode=view&id=12") {
		t.Fatalf("doc link not rewritten: %q", sentBody)
	}
	if len(api.addedLinks) != 1 || api.addedLinks[0] != [4]string{"experiments", "13", "items", "12"} {
		t.Fatalf("addedLinks = %v", api.addedLinks)
	}
}

func TestPullConflictAndGitMergeFlow(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	baseBody := "first\nmiddle\nlast\n"
	localBody := "local first\nmiddle\nlast\n"
	remoteBody := "first\nmiddle\nremote last\n"

	if err := os.WriteFile(docPath, []byte("---\nid: 7\nentity: experiments\nprofile: test\n---\n\n"+localBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "7", map[string]any{
		"remote_base": baseBody,
		"local_base":  baseBody,
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/7"] = map[string]any{"body": remoteBody, "content_type": 2, "userid": 1, "team": 7}

	var out, errBuf bytes.Buffer
	_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "local changes conflict") {
		t.Fatalf("expected pull conflict, got: %v", err)
	}
	if _, err := os.Stat(sync.BaseSidecarPath(docPath)); err != nil {
		t.Fatalf("missing .base.md sidecar: %v", err)
	}
	if _, err := os.Stat(sync.SidecarPath(docPath)); err != nil {
		t.Fatalf("missing .remote.md sidecar: %v", err)
	}

	rawRemote, _ := os.ReadFile(sync.SidecarPath(docPath))
	if err := os.WriteFile(sync.SidecarPath(docPath), bytes.ReplaceAll(rawRemote, []byte("\n"), []byte("\r\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := sync.Merge(context.Background(), docPath, testConfig(), "", false, &out); err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if !strings.Contains(out.String(), "merged cleanly") {
		t.Fatalf("unexpected merge output: %q", out.String())
	}
	if _, err := os.Stat(sync.BaseSidecarPath(docPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .base.md removed after merge")
	}
	if _, err := os.Stat(sync.SidecarPath(docPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .remote.md removed after merge")
	}

	rawMerged, _ := os.ReadFile(docPath)
	_, mergedBody, err := frontmatter.Parse(string(rawMerged))
	if err != nil {
		t.Fatal(err)
	}
	if mergedBody != "local first\nmiddle\nremote last\n" {
		t.Fatalf("mergedBody = %q", mergedBody)
	}

	out.Reset()
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("regular push after merge failed: %v", err)
	}
	if len(api.patches) != 1 || api.patches[0]["body"] != "local first\nmiddle\nremote last\n" {
		t.Fatalf("unexpected patch after merge: %+v", api.patches)
	}
}

func TestPullMetadataMergeAndNoBaseConflict(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 9\nentity: experiments\nprofile: test\ntitle: Local Edit\ncategory: Old Cat\ntags:\n- local\n---\n\nlocal body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "9", map[string]any{
		"remote_base": "base body\n",
		"local_base":  "base body\n",
		"meta_base":   map[string]any{"title": "Old Title", "category": "Old Cat"},
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/9"] = map[string]any{
		"body":           "base body\n",
		"title":          "Web Title",
		"category_title": "Web Cat",
		"tags":           "web|shared",
		"content_type":   2,
	}

	var out, errBuf bytes.Buffer
	summary, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
	if err != nil {
		t.Fatalf("metadata-only Pull failed: %v", err)
	}
	if summary != sync.UpToDate {
		t.Fatalf("summary = %q, want %q", summary, sync.UpToDate)
	}
	doc, err := sync.ReadDocument(docPath, testConfig())
	if err != nil {
		t.Fatal(err)
	}

	if doc.Meta.Values["title"] != "Local Edit" {
		t.Fatalf("local title edit lost: %v", doc.Meta.Values["title"])
	}
	if doc.Meta.Values["category"] != "Web Cat" {
		t.Fatalf("remote category not pulled: %v", doc.Meta.Values["category"])
	}
	if string(doc.Body) != "local body\n" {
		t.Fatalf("local dirty body changed: %q", doc.Body)
	}

	doc2 := filepath.Join(dir, "other.md")
	if err := os.WriteFile(doc2, []byte("---\nid: 10\nentity: experiments\nprofile: test\n---\n\nmy local notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	api.entities["experiments/10"] = map[string]any{"body": "server text\n", "content_type": 2}
	_, err = sync.Pull(context.Background(), doc2, api, testConfig(), "", &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "base unavailable; remote written to other.remote.md") {
		t.Fatalf("expected no-base conflict error, got: %v", err)
	}
	sidecarBytes, err := os.ReadFile(filepath.Join(dir, "other.remote.md"))
	if err != nil || string(sidecarBytes) != "server text\n" {
		t.Fatalf("unexpected sidecar: %q err=%v", sidecarBytes, err)
	}
}

func TestMergeResolvedWithoutGitAndRefusesAttachmentConflict(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 11\nentity: experiments\nprofile: test\n---\n\nresolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sync.BaseSidecarPath(docPath), []byte("---\nid: 11\nentity: experiments\nprofile: test\n---\n\nbase\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sync.SidecarPath(docPath), []byte("---\nid: 11\nentity: experiments\nprofile: test\n---\n\n[img](fig.png)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fig.png.remote"), []byte("remote img"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "11", map[string]any{
		"remote_base":    "base\n",
		"local_base":     "base\n",
		"pending_remote": "[img](fig.png)\n",
	}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := sync.Merge(context.Background(), docPath, testConfig(), "", false, &out); err == nil || !strings.Contains(err.Error(), "attachment conflicts remain: fig.png.remote") {
		t.Fatalf("expected attachment conflict refusal, got: %v", err)
	}

	t.Setenv("PATH", "")
	if err := sync.Merge(context.Background(), docPath, testConfig(), "", true, &out); err != nil {
		t.Fatalf("Merge --resolved without git failed: %v", err)
	}
	saved, _ := state.Load("https://e.example", "experiments", "11")
	if saved["remote_base"] != "[img](fig.png)\n" || saved["local_base"] != "[img](fig.png)\n" {
		t.Fatalf("pending_remote not promoted: %v", saved)
	}
	if _, hasPending := saved["pending_remote"]; hasPending {
		t.Fatalf("pending_remote should be cleared: %v", saved)
	}
}

func TestPushPendingCreateForcePatchFailurePreservesRemotePathsAndConflict(t *testing.T) {

	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(filepath.Join(dir, "secret.csv"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docPath, []byte("---\nid: 21\nentity: experiments\nprofile: test\n---\n\n[s](secret.csv)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "21", map[string]any{
		"remote_base":    "",
		"local_base":     "",
		"meta_base":      map[string]any{},
		"pending_create": true,
		"body_sent":      true,
		"pending_remote": "[s](secret.csv)\n",
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()

	api.entities["experiments/21"] = map[string]any{"body": "clean remote\n", "content_type": 2, "userid": 1, "team": 7}
	api.failPatchOnce = true

	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err == nil {
		t.Fatal("expected PATCH failure")
	}
	if len(api.uploaded) != 0 {
		t.Fatalf("remote-linked secret.csv must not be uploaded during failed force push: %v", api.uploaded)
	}

	api.patches = nil
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "remote changed") {
		t.Fatalf("expected conflict on plain push after failed force PATCH, got: %v", err)
	}
	if len(api.patches) != 0 {
		t.Fatalf("plain push must not PATCH on unresolved conflict")
	}

	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("second force push failed: %v", err)
	}
	if len(api.uploaded) != 0 {
		t.Fatalf("secret.csv was uploaded after remote_paths should have been preserved: %v", api.uploaded)
	}
}

func TestPushMidUploadLockOrHTMLSwitchRefusedEvenWithForce(t *testing.T) {
	for _, mode := range []string{"lock", "html"} {
		for _, force := range []bool{false, true} {
			name := fmt.Sprintf("%s_force=%v", mode, force)
			t.Run(name, func(t *testing.T) {
				setIsolatedHome(t)
				dir := t.TempDir()
				docPath := filepath.Join(dir, "report.md")
				if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("payload"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(docPath, []byte("---\nid: 22\nentity: experiments\nprofile: test\n---\n\n[a](a.bin)\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := state.Save("https://e.example", "experiments", "22", map[string]any{
					"remote_base": "old\n",
					"local_base":  "old\n",
				}); err != nil {
					t.Fatal(err)
				}

				api := newWriteFakeAPI()
				api.entities["experiments/22"] = map[string]any{"body": "old\n", "content_type": 2, "userid": 1, "team": 7}
				api.onUpload = func(entity string, eid int, _ string) {
					doc := api.entities[fmt.Sprintf("%s/%d", entity, eid)]
					if mode == "lock" {
						doc["locked"] = 1
					} else {
						doc["content_type"] = 1
					}
				}

				var out, errBuf bytes.Buffer
				_, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{Force: force, WorkDir: dir}, &out, &errBuf)
				if err == nil {
					t.Fatalf("expected refusal when %s toggled mid-upload", mode)
				}
				if len(api.patches) != 0 {
					t.Fatalf("PATCH must not run after mid-upload %s toggle", mode)
				}
			})
		}
	}
}

func TestPullRefusesOverwritingConcurrentLocalEdit(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 23\nentity: experiments\nprofile: test\n---\n\nbase\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "23", map[string]any{
		"remote_base": "base\n",
		"local_base":  "base\n",
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/23"] = map[string]any{"body": "web edit\n", "content_type": 2}
	api.onGet = func(_ string, _ int) {
		_ = os.WriteFile(docPath, []byte("---\nid: 23\nentity: experiments\nprofile: test\n---\n\nconcurrent editor save\n"), 0o644)
	}

	var out, errBuf bytes.Buffer
	_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "local document changed during pull") {
		t.Fatalf("expected concurrent local edit refusal, got: %v", err)
	}
	got, err := os.ReadFile(docPath)
	if err != nil || !strings.Contains(string(got), "concurrent editor save") {
		t.Fatalf("concurrent local edit was overwritten: %q err=%v", got, err)
	}
	saved, _ := state.Load("https://e.example", "experiments", "23")
	if saved["remote_base"] != "base\n" {
		t.Fatalf("state base must not advance after aborted pull: %v", saved)
	}
}

func TestPullRemoteTitleCannotAddFrontMatterKeys(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 23\nentity: experiments\nprofile: test\n---\n\nbase\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "23", map[string]any{
		"remote_base": "base\n",
		"local_base":  "base\n",
	}); err != nil {
		t.Fatal(err)
	}

	for _, sep := range []string{"\u2028", "\u2029", "\u0085"} {
		title := "Weekly report" + sep + "attachments:" + sep + "- /etc/hosts"
		api := newWriteFakeAPI()
		api.entities["experiments/23"] = map[string]any{"body": "base\n", "content_type": 2, "title": title, "tags": title}

		var out, errBuf bytes.Buffer
		if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		doc, err := sync.ReadDocument(docPath, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if doc.Meta.Has("attachments") || doc.Meta.Values["title"] != title {
			t.Fatalf("remote title must stay one scalar and never list Attachments: %#v", doc.Meta.Values)
		}
	}
}

func TestFirstPushKeepsLocalBodyBytes(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	crlfBody := "Line one\r\n\r\nLine two\r\n"
	if err := os.WriteFile(docPath, []byte("---\r\ntitle: New\r\n---\r\n\r\n"+crlfBody), 0o644); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	got, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "id: 42\n") || !strings.HasSuffix(string(got), "---\n\n"+crlfBody) {
		t.Fatalf("first push must add the id and keep the exact local body bytes:\ngot=%q", got)
	}
	if body, _ := api.entities["experiments/42"]["body"].(string); strings.Contains(body, "\r") || !strings.Contains(body, "Line two") {
		t.Fatalf("remote body must be the normalized local body: %q", body)
	}
}

func TestFirstPushRefusesOverwritingConcurrentLocalEdit(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: New\n---\n\nhello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.onCreate = func() {
		_ = os.WriteFile(docPath, []byte("---\ntitle: New\n---\n\nconcurrent editor save\n"), 0o644)
	}
	var out, errBuf bytes.Buffer
	_, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "created experiments/42") || !strings.Contains(err.Error(), "changed during push") {
		t.Fatalf("expected concurrent local edit refusal naming the created Entity, got: %v", err)
	}
	if got, _ := os.ReadFile(docPath); string(got) != "---\ntitle: New\n---\n\nconcurrent editor save\n" {
		t.Fatalf("concurrent local edit was overwritten: %q", got)
	}
	if len(api.patches) != 0 {
		t.Fatalf("push must stop before sending a body: %v", api.patches)
	}

	api.onCreate = nil
	out.Reset()
	errBuf.Reset()
	_, err = sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "restore 'id: 42'") {
		t.Fatalf("subsequent push without id must be caught by CheckTrackedPath, got: %v", err)
	}
	if len(api.created) != 1 {
		t.Fatalf("second push without id created a duplicate entity: created=%v", api.created)
	}

	if err := os.WriteFile(docPath, []byte("---\nid: 42\ntitle: New\n---\n\nconcurrent editor save\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("recovery push after restoring id failed: %v", err)
	}
	if got := api.entities["experiments/42"]["body"]; !strings.Contains(fmt.Sprint(got), "concurrent editor save") {
		t.Fatalf("recovery push did not send concurrent edit: %v", got)
	}
	saved, err := state.Load("https://e.example", "experiments", "42")
	if err != nil {
		t.Fatal(err)
	}
	if _, pending := saved["pending_create"]; pending {
		t.Fatalf("pending_create should be cleared after recovery push: %v", saved)
	}
}

func TestNewDocumentsAndConflictSidecarsDefaultTo0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode bits are not enforced on Windows")
	}
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := sync.WriteNewDocNoClobber(docPath, "---\nid: 24\nentity: experiments\nprofile: test\n---\n\nlocal secret\n"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(docPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("new doc perm = %o, want 0600", info.Mode().Perm())
	}
	if err := state.Save("https://e.example", "experiments", "24", map[string]any{
		"remote_base": "base\n",
		"local_base":  "base\n",
	}); err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	api.entities["experiments/24"] = map[string]any{"body": "remote\n", "content_type": 2, "userid": 1, "team": 7}
	var out, errBuf bytes.Buffer
	_, _ = sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	for _, sidecar := range []string{sync.BaseSidecarPath(docPath), sync.SidecarPath(docPath)} {
		si, err := os.Stat(sidecar)
		if err != nil {
			t.Fatalf("stat %s: %v", sidecar, err)
		}
		if si.Mode().Perm() != 0o600 {
			t.Fatalf("sidecar %s perm = %o, want 0600", filepath.Base(sidecar), si.Mode().Perm())
		}
	}
}

func TestPushNumericTitleChangeNotTreatedAsUnchanged(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 25\nentity: experiments\nprofile: test\ntitle: '001'\n---\n\nsame body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "25", map[string]any{
		"remote_base": "same body\n",
		"local_base":  "same body\n",
		"meta_base":   map[string]any{"title": "1"},
	}); err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	api.entities["experiments/25"] = map[string]any{"body": "same body\n", "title": "1", "content_type": 2, "userid": 1, "team": 7}

	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if len(api.patches) != 1 || api.patches[0]["title"] != "001" {
		t.Fatalf("expected PATCH with title='001', got patches=%+v", api.patches)
	}
}

func TestPushUnchangedConvergedDocumentUsesNoWritesOrUploadsList(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("converged-png"), 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: Converged\ntags:\n- alpha\n---\n\nSee ![fig](fig.png)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("initial Push failed: %v", err)
	}
	if initCounts := api.callCountsSince(0); initCounts["me"] != 0 {
		t.Fatalf("plain Markdown creation must not call /users/me, got counts=%v", initCounts)
	}
	embedded := make([]any, len(api.uploads["experiments/42"]))
	for i, u := range api.uploads["experiments/42"] {
		embedded[i] = u
	}
	api.entities["experiments/42"]["uploads"] = embedded
	api.entities["experiments/42"]["tags"] = "alpha"

	start := len(api.calls)
	out.Reset()
	errBuf.Reset()
	summary, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	if err != nil {
		t.Fatalf("converged re-Push failed: %v", err)
	}
	if summary != "pushed (body unchanged)" {
		t.Fatalf("summary = %q, want pushed (body unchanged)", summary)
	}
	counts := api.callCountsSince(start)
	total := len(api.calls[start:])
	if counts["get"] != 1 || counts["me"] != 0 || total != 1 {
		t.Fatalf("converged re-push API budget exceeded (want get==1, me==0, no other calls): total=%d counts=%v", total, counts)
	}
}

func TestPushMultipleNewUploadsFetchesUploadsListOnce(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	files := map[string]string{
		"a.png": "png-a",
		"b.csv": "col\n1\n",
		"c.txt": "note-c",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: Batch Uploads\n---\n\n![a](a.png) [b](b.csv) [c](c.txt)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	start := len(api.calls)
	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	counts := api.callCountsSince(start)
	if counts["upload"] != 3 {
		t.Fatalf("upload calls = %d, want 3 (%v)", counts["upload"], counts)
	}
	if counts["uploads"] > 1 {
		t.Fatalf("post-upload metadata completion must fetch uploads list at most once for N uploads, got %d (%v)", counts["uploads"], counts)
	}
	body, _ := api.entities["experiments/42"]["body"].(string)
	for _, want := range []string{"name=a.png", "name=b.csv", "name=c.txt"} {
		if !strings.Contains(body, want) {
			t.Fatalf("patched body missing %q: %q", want, body)
		}
	}
}

func TestPullAndFetchSkipDownloadWhenLocalSHA256Matches(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	data := []byte("stable-attachment-bytes")
	sum := sha256.Sum256(data)
	uploadEntry := map[string]any{
		"id":             json.Number("101"),
		"real_name":      "data.csv",
		"long_name":      "ab/101-data.csv",
		"storage":        1,
		"hash_algorithm": "sha256",
		"hash":           hex.EncodeToString(sum[:]),
	}

	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 32\nentity: experiments\nprofile: test\n---\n\nold\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "32", map[string]any{
		"remote_base": "old\n",
		"local_base":  "old\n",
	}); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.downloads[101] = data
	api.uploads["experiments/32"] = []map[string]any{uploadEntry}
	api.entities["experiments/32"] = map[string]any{
		"id":           json.Number("32"),
		"content_type": 2,
		"body":         "v1 [d](app/download.php?f=ab/101-data.csv&name=data.csv&storage=1)\n",
		"uploads":      []any{uploadEntry},
	}

	start := len(api.calls)
	var out, errBuf bytes.Buffer
	if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
		t.Fatalf("first Pull failed: %v", err)
	}
	if got := api.callCountsSince(start)["download"]; got != 1 {
		t.Fatalf("first Pull downloads = %d, want 1", got)
	}

	api.entities["experiments/32"]["body"] = "v2 [d](app/download.php?f=ab/101-data.csv&name=data.csv&storage=1)\n"
	start = len(api.calls)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
		t.Fatalf("second Pull failed: %v", err)
	}
	if got := api.callCountsSince(start)["download"]; got != 0 {
		t.Fatalf("second Pull with matching local SHA-256 must skip download, got %d", got)
	}

	start = len(api.calls)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Fetch(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
		t.Fatalf("Fetch on existing matching file failed: %v", err)
	}
	if got := api.callCountsSince(start)["download"]; got != 0 {
		t.Fatalf("Fetch with matching local SHA-256 must skip download, got %d", got)
	}

	if err := os.Remove(filepath.Join(dir, "data.csv")); err != nil {
		t.Fatal(err)
	}
	start = len(api.calls)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Fetch(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
		t.Fatalf("Fetch after removing local file failed: %v", err)
	}
	if got := api.callCountsSince(start)["download"]; got != 1 {
		t.Fatalf("Fetch with missing local file downloads = %d, want 1", got)
	}
}

func TestPushUnknownCatalogValueListsAvailableEntries(t *testing.T) {
	cases := []struct {
		name       string
		field      string
		value      string
		categories []map[string]any
		statuses   []map[string]any
		dryRun     bool
		want       string
	}{
		{
			name:       "unknown category name dry run",
			field:      "category",
			value:      "Nope",
			categories: []map[string]any{{"id": json.Number("1"), "title": "Alpha"}, {"id": json.Number("2"), "title": "Beta"}},
			dryRun:     true,
			want:       "category not found: Nope (available: Alpha, Beta)",
		},
		{
			name:     "unknown numeric status id dry run",
			field:    "status",
			value:    "99",
			statuses: []map[string]any{{"id": json.Number("3"), "title": "Running"}, {"id": json.Number("4"), "title": "Done"}},
			dryRun:   true,
			want:     "status not found: 99 (available: Running, Done)",
		},
		{
			name:     "unknown status name",
			field:    "status",
			value:    "Nope",
			statuses: []map[string]any{{"id": json.Number("3"), "title": "Running"}},
			want:     "status not found: Nope (available: Running)",
		},
		{
			name:  "empty catalog",
			field: "category",
			value: "Nope",
			want:  "category not found: Nope (none configured)",
		},
		{
			name:       "only entries without valid id",
			field:      "category",
			value:      "Nope",
			categories: []map[string]any{{"title": "NoID"}, {"id": "x", "title": "BadID"}},
			want:       "category not found: Nope (none configured)",
		},
		{
			name:  "labels fall back, quote, skip and dedupe",
			field: "category",
			value: "Nope",
			categories: []map[string]any{
				{"id": json.Number("5"), "title": "123"},
				{"id": json.Number("6"), "title": ""},
				{"id": json.Number("7"), "title": "a, b"},
				{"id": json.Number("8"), "title": " pad"},
				{"title": "NoID"},
				{"id": "x", "title": "BadID"},
				{"id": json.Number("9"), "title": "Alpha"},
				{"id": json.Number("10"), "title": "Alpha"},
				{"id": json.Number("11"), "title": "Gamma"},
			},
			want: `category not found: Nope (available: 5, 6, "a, b", " pad", Alpha, Gamma)`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setIsolatedHome(t)
			dir := t.TempDir()
			docPath := filepath.Join(dir, "report.md")
			content := "---\nid: 1\nentity: experiments\nprofile: test\n" + tc.field + ": '" + tc.value + "'\n---\n\nbody\n"
			if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := state.Save("https://e.example", "experiments", "1", map[string]any{
				"remote_base": "body\n",
				"local_base":  "body\n",
			}); err != nil {
				t.Fatal(err)
			}
			api := newWriteFakeAPI()
			api.entities["experiments/1"] = map[string]any{"body": "body\n", "content_type": 2, "userid": 1, "team": 7}
			api.categories["experiments"] = tc.categories
			api.statuses["experiments"] = tc.statuses
			var out, errBuf bytes.Buffer
			_, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{DryRun: tc.dryRun, WorkDir: dir}, &out, &errBuf)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got error %v, want %q", err, tc.want)
			}
			if len(api.patches) != 0 {
				t.Fatalf("expected no PATCH, got %+v", api.patches)
			}
		})
	}
}

func TestPullAndFetchVerifyAttachmentSHA256(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	initialDoc := "---\nid: 33\nentity: experiments\nprofile: test\n---\n\nold\n"
	if err := os.WriteFile(docPath, []byte(initialDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "33", map[string]any{
		"remote_base": "old\n",
		"local_base":  "old\n",
	}); err != nil {
		t.Fatal(err)
	}

	expected := []byte("expected-bytes")
	sum := sha256.Sum256(expected)
	uploadEntry := map[string]any{
		"id":             json.Number("201"),
		"real_name":      "data.csv",
		"long_name":      "ab/201-data.csv",
		"storage":        1,
		"hash_algorithm": "sha256",
		"hash":           hex.EncodeToString(sum[:]),
	}
	api := newWriteFakeAPI()
	api.downloads[201] = []byte("corrupted-bytes")
	api.uploads["experiments/33"] = []map[string]any{uploadEntry}
	api.entities["experiments/33"] = map[string]any{
		"id":           json.Number("33"),
		"content_type": 2,
		"body":         "updated [d](app/download.php?f=ab/201-data.csv&name=data.csv&storage=1)\n",
		"uploads":      []any{uploadEntry},
	}

	var out, errBuf bytes.Buffer
	_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "failed SHA-256 verification") {
		t.Fatalf("Pull must fail on corrupted attachment SHA-256, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "data.csv")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Pull must not write corrupted attachment to disk, statErr=%v", statErr)
	}
	if got, _ := os.ReadFile(docPath); string(got) != initialDoc {
		t.Fatalf("Pull must not rewrite document after SHA-256 failure: %q", got)
	}
	if saved, _ := state.Load("https://e.example", "experiments", "33"); saved["remote_base"] != "old\n" {
		t.Fatalf("Pull must not advance saved base after SHA-256 failure: %v", saved)
	}

	out.Reset()
	errBuf.Reset()
	_, err = sync.Fetch(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "failed SHA-256 verification") {
		t.Fatalf("Fetch must fail on corrupted attachment SHA-256, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "data.csv")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Fetch must not write corrupted attachment to disk, statErr=%v", statErr)
	}
}

func TestPullAndFetchRejectDocumentAndSidecarAttachmentCollisions(t *testing.T) {
	t.Run("normal_pull_and_fetch_reject_doc_name_collision", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		initialDoc := "---\nid: 34\nentity: experiments\nprofile: test\n---\n\nold\n"
		if err := os.WriteFile(docPath, []byte(initialDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "34", map[string]any{
			"remote_base": "old\n",
			"local_base":  "old\n",
		}); err != nil {
			t.Fatal(err)
		}
		plainAtt := []byte("plain markdown attachment without elport front matter\n")
		sum := sha256.Sum256(plainAtt)
		uploadEntry := map[string]any{
			"id":             json.Number("202"),
			"real_name":      "report.md",
			"long_name":      "ab/202-report.md",
			"storage":        1,
			"hash_algorithm": "sha256",
			"hash":           hex.EncodeToString(sum[:]),
		}
		api := newWriteFakeAPI()
		api.downloads[202] = plainAtt
		api.uploads["experiments/34"] = []map[string]any{uploadEntry}
		api.entities["experiments/34"] = map[string]any{
			"id":           json.Number("34"),
			"content_type": 2,
			"body":         "see [att](app/download.php?f=ab/202-report.md&name=report.md&storage=1)\n",
			"uploads":      []any{uploadEntry},
		}

		var out, errBuf bytes.Buffer
		_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "document filename conflicts with attachment: report.md") {
			t.Fatalf("Pull must reject attachment colliding with docPath, got: %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(dir, "report.md.remote")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Pull must not write report.md.remote on collision, statErr=%v", statErr)
		}
		if got, _ := os.ReadFile(docPath); string(got) != initialDoc {
			t.Fatalf("Pull must not overwrite docPath on collision: %q", got)
		}

		out.Reset()
		errBuf.Reset()
		_, err = sync.Fetch(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "document filename conflicts with attachment: report.md") {
			t.Fatalf("Fetch must reject attachment colliding with docPath, got: %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(dir, "report.md.remote")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Fetch must not write report.md.remote on collision, statErr=%v", statErr)
		}
	})

	t.Run("no_base_conflict_and_sidecar_name_collision_rejected_in_pull", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 35\nentity: experiments\nprofile: test\n---\n\nlocal unsynced\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		plainAtt := []byte("plain attachment\n")
		sum := sha256.Sum256(plainAtt)
		uploadEntry := map[string]any{
			"id":             json.Number("203"),
			"real_name":      "report.md",
			"long_name":      "ab/203-report.md",
			"storage":        1,
			"hash_algorithm": "sha256",
			"hash":           hex.EncodeToString(sum[:]),
		}
		api := newWriteFakeAPI()
		api.downloads[203] = plainAtt
		api.uploads["experiments/35"] = []map[string]any{uploadEntry}
		api.entities["experiments/35"] = map[string]any{
			"id":           json.Number("35"),
			"content_type": 2,
			"body":         "remote [att](app/download.php?f=ab/203-report.md&name=report.md&storage=1)\n",
			"uploads":      []any{uploadEntry},
		}

		var out, errBuf bytes.Buffer
		_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "document filename conflicts with attachment: report.md") {
			t.Fatalf("noBaseConflict Pull must reject attachment colliding with docPath, got: %v", err)
		}
		if _, statErr := os.Stat(sync.SidecarPath(docPath)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("noBaseConflict Pull must not write sidecar on collision, statErr=%v", statErr)
		}

		doc2 := filepath.Join(dir, "other.md")
		if err := os.WriteFile(doc2, []byte("---\nid: 36\nentity: experiments\nprofile: test\n---\n\nold\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "36", map[string]any{
			"remote_base": "old\n",
			"local_base":  "old\n",
		}); err != nil {
			t.Fatal(err)
		}
		sidecarEntry := map[string]any{
			"id":             json.Number("204"),
			"real_name":      "other.remote.md",
			"long_name":      "ab/204-other.remote.md",
			"storage":        1,
			"hash_algorithm": "sha256",
			"hash":           hex.EncodeToString(sum[:]),
		}
		api.downloads[204] = plainAtt
		api.uploads["experiments/36"] = []map[string]any{sidecarEntry}
		api.entities["experiments/36"] = map[string]any{
			"id":           json.Number("36"),
			"content_type": 2,
			"body":         "remote [att](app/download.php?f=ab/204-other.remote.md&name=other.remote.md&storage=1)\n",
			"uploads":      []any{sidecarEntry},
		}
		out.Reset()
		errBuf.Reset()
		_, err = sync.Pull(context.Background(), doc2, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "sidecar conflicts with attachment: other.remote.md") {
			t.Fatalf("Pull must reject attachment colliding with sidecar path, got: %v", err)
		}
	})
}

func TestPullKeepsRegeneratedLocalAttachmentAndSkipsNoopDocRewrite(t *testing.T) {
	t.Run("regenerated_local_attachment_kept_when_remote_unchanged", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figPath := filepath.Join(dir, "fig1.png")
		if err := os.WriteFile(figPath, []byte("old-fig-v1"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\ntitle: Regen\nformat: markdown\n---\n\n![fig](fig1.png)\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		api := newWriteFakeAPI()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push failed: %v", err)
		}

		if err := os.WriteFile(figPath, []byte("regenerated-fig-v2"), 0o644); err != nil {
			t.Fatal(err)
		}

		start := len(api.calls)
		out.Reset()
		errBuf.Reset()
		summary, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("Pull failed on regenerated local attachment when remote unchanged: %v", err)
		}
		if summary != sync.UpToDate {
			t.Fatalf("summary = %q, want %q", summary, sync.UpToDate)
		}
		if got, _ := os.ReadFile(figPath); string(got) != "regenerated-fig-v2" {
			t.Fatalf("regenerated local attachment was overwritten: %q", got)
		}
		if _, statErr := os.Stat(filepath.Join(dir, "fig1.png.remote")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("unexpected fig1.png.remote conflict file created: %v", statErr)
		}
		if got := api.callCountsSince(start)["download"]; got != 0 {
			t.Fatalf("Pull on unchanged remote with existing local attachment downloaded %d times, want 0", got)
		}

		if err := os.Remove(figPath); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Pull failed when restoring deleted attachment: %v", err)
		}
		if got, err := os.ReadFile(figPath); err != nil || string(got) != "old-fig-v1" {
			t.Fatalf("deleted attachment was not restored: got=%q err=%v", got, err)
		}

		if err := os.Remove(figPath); err != nil {
			t.Fatal(err)
		}
		targetOutside := filepath.Join(t.TempDir(), "outside.png")
		if err := os.WriteFile(targetOutside, []byte("outside"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetOutside, figPath); err == nil {
			out.Reset()
			errBuf.Reset()
			if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err == nil || !strings.Contains(err.Error(), "unsafe attachment destination") {
				t.Fatalf("expected unsafe attachment destination error on symlink during no-op pull, got %v", err)
			}
		}
	})

	t.Run("noop_pull_does_not_rewrite_doc_or_bump_mtime", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		rawDoc := "---\r\n# yaml comment to preserve\r\nid: 37\r\nentity: experiments\r\nprofile: test\r\ntitle: Keep\r\ntags:\r\n- ' beta '\r\n- alpha\r\n- ~\r\n---\r\n\r\nsame body\r\n"
		if err := os.WriteFile(docPath, []byte(rawDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
		if err := os.Chtimes(docPath, past, past); err != nil {
			t.Fatal(err)
		}
		beforeInfo, err := os.Stat(docPath)
		if err != nil {
			t.Fatal(err)
		}

		if err := state.Save("https://e.example", "experiments", "37", map[string]any{
			"remote_base":  "same body\n",
			"local_base":   "same body\n",
			"meta_base":    map[string]any{"title": "Keep"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/37"] = map[string]any{
			"id":           37,
			"title":        "Keep",
			"tags":         "alpha|beta",
			"body":         "same body\n",
			"content_type": 2,
		}

		var out, errBuf bytes.Buffer
		summary, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("no-op Pull failed: %v", err)
		}
		if summary != sync.UpToDate {
			t.Fatalf("summary = %q, want %q", summary, sync.UpToDate)
		}
		gotBytes, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotBytes) != rawDoc {
			t.Fatalf("no-op Pull modified document bytes:\ngot:  %q\nwant: %q", string(gotBytes), rawDoc)
		}
		afterInfo, err := os.Stat(docPath)
		if err != nil {
			t.Fatal(err)
		}
		if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
			t.Fatalf("no-op Pull bumped mtime: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
		}

		out.Reset()
		errBuf.Reset()
		statusSummary, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil || statusSummary != sync.UpToDate || strings.Contains(out.String(), "tags +:") {
			t.Fatalf("status with padded/null tags: summary=%q err=%v stdout=\n%s", statusSummary, err, out.String())
		}
	})

	t.Run("noop_pull_detects_mid_pull_doc_edit_or_delete", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 38\nentity: experiments\nprofile: test\ntitle: Same\n---\n\nsame body\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "38", map[string]any{
			"remote_base":  "same body\n",
			"local_base":   "same body\n",
			"meta_base":    map[string]any{"title": "Same"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/38"] = map[string]any{
			"id":           38,
			"title":        "Same",
			"body":         "same body\n",
			"content_type": 2,
		}
		api.onGet = func(_ string, _ int) {
			_ = os.WriteFile(docPath, []byte("---\nid: 38\nentity: experiments\nprofile: test\ntitle: Same\n---\n\nmid-pull edit\n"), 0o644)
		}

		var out, errBuf bytes.Buffer
		_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "local document changed during pull") {
			t.Fatalf("no-op Pull must fail when docPath changes mid-pull, got: %v", err)
		}
	})

	t.Run("repro_a_subdirectory_regenerated_with_unrelated_root_basename_triggers_conflict", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "figs"), 0o755); err != nil {
			t.Fatal(err)
		}
		subPath := filepath.Join(dir, "figs", "data.csv")
		if err := os.WriteFile(subPath, []byte("original,1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\ntitle: Subdir\nformat: markdown\n---\n\n[d](figs/data.csv)\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		api := newWriteFakeAPI()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push failed: %v", err)
		}
		pushedDoc, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(subPath, []byte("regenerated,2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rootPath := filepath.Join(dir, "data.csv")
		if err := os.WriteFile(rootPath, []byte("unrelated,999\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		out.Reset()
		errBuf.Reset()
		_, err = sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "attachment conflicts written to: data.csv.remote") {
			t.Fatalf("Pull must detect attachment conflict when reverse-transclusion falls back to basename, got: %v", err)
		}
		if got, _ := os.ReadFile(docPath); string(got) != string(pushedDoc) {
			t.Fatalf("Pull must not rewrite report.md to point at unrelated root data.csv:\ngot:  %q\nwant: %q", string(got), string(pushedDoc))
		}
		if got, _ := os.ReadFile(rootPath); string(got) != "unrelated,999\n" {
			t.Fatalf("Pull must not overwrite unrelated root data.csv: %q", got)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "data.csv.remote")); err != nil || string(got) != "original,1\n" {
			t.Fatalf("data.csv.remote missing or wrong content: got=%q err=%v", got, err)
		}
	})

	t.Run("repro_b_deleted_older_duplicate_after_fetch_triggers_conflict", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		oldBytes := []byte("old-upload-5")
		newBytes := []byte("new-upload-10")
		oldSum := sha256.Sum256(oldBytes)
		newSum := sha256.Sum256(newBytes)
		upOld := map[string]any{
			"id":             json.Number("5"),
			"real_name":      "fig.png",
			"long_name":      "aa/5-fig.png",
			"storage":        1,
			"hash_algorithm": "sha256",
			"hash":           hex.EncodeToString(oldSum[:]),
		}
		upNew := map[string]any{
			"id":             json.Number("10"),
			"real_name":      "fig.png",
			"long_name":      "bb/10-fig.png",
			"storage":        1,
			"hash_algorithm": "sha256",
			"hash":           hex.EncodeToString(newSum[:]),
		}

		remoteBody := "![f](https://e.example/app/download.php?f=bb%2F10-fig.png&name=fig.png&storage=1)\n"
		docPath := filepath.Join(dir, "report.md")
		initialDoc := "---\nid: 39\nentity: experiments\nprofile: test\n---\n\n![f](fig-10.png)\n"
		if err := os.WriteFile(docPath, []byte(initialDoc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fig-10.png"), newBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "39", map[string]any{
			"remote_base":  remoteBody,
			"local_base":   "![f](fig-10.png)\n",
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}

		api := newWriteFakeAPI()
		api.downloads[5] = oldBytes
		api.downloads[10] = newBytes
		api.uploads["experiments/39"] = []map[string]any{upOld, upNew}
		api.entities["experiments/39"] = map[string]any{
			"id":           json.Number("39"),
			"content_type": 2,
			"body":         remoteBody,
			"uploads":      []any{upOld, upNew},
		}

		var out, errBuf bytes.Buffer
		if _, err := sync.Fetch(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}

		api.uploads["experiments/39"] = []map[string]any{upNew}
		api.entities["experiments/39"]["uploads"] = []any{upNew}

		out.Reset()
		errBuf.Reset()
		_, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "attachment conflicts written to: fig.png.remote") {
			t.Fatalf("Pull must detect conflict when deleted duplicate renames #10 to fig.png over stale fig.png, got: %v", err)
		}
		if got, _ := os.ReadFile(docPath); string(got) != initialDoc {
			t.Fatalf("Pull must not rewrite report.md to point at stale fig.png:\ngot:  %q\nwant: %q", string(got), initialDoc)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "fig.png")); !bytes.Equal(got, oldBytes) {
			t.Fatalf("Pull must not overwrite existing fig.png: %q", got)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "fig.png.remote")); err != nil || !bytes.Equal(got, newBytes) {
			t.Fatalf("fig.png.remote must hold upload #10 bytes: got=%q err=%v", got, err)
		}
	})
}

func TestStatusReportsMetadataTagsAndFormatSwitchWithoutCatalogCalls(t *testing.T) {
	t.Run("edited_metadata_tags_and_format_switch", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		content := "---\nid: 50\nentity: experiments\nprofile: test\ntitle: New Title\ncategory: Analysis\nstatus: Done\nformat: markdown\ntags:\n- existing\n- alpha\n- alpha\n- beta\n---\n\nbody\n"
		if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "50", map[string]any{
			"remote_base":  "<p>body</p>\n",
			"local_base":   "body\n",
			"meta_base":    map[string]any{"title": "Old Title", "category": "Synthesis", "status": "Running"},
			"content_type": 1,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/50"] = map[string]any{
			"id":             50,
			"title":          "Old Title",
			"category":       1,
			"category_title": "Synthesis",
			"status":         2,
			"status_title":   "Running",
			"tags":           "existing|remote-only",
			"content_type":   1,
			"body":           "<p>body</p>\n",
		}

		var out, errBuf bytes.Buffer
		summary, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("Status failed: %v", err)
		}
		counts := api.callCountsSince(0)
		if counts["categories"] != 0 || counts["statuses"] != 0 {
			t.Fatalf("Status must not call categories or statuses APIs, got counts=%v", counts)
		}
		for _, want := range []string{
			"format: html → markdown\n",
			"metadata: title, category, status\n",
			"tags +: alpha, beta\n",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("Status stdout missing %q:\n%s", want, out.String())
			}
		}
		for _, want := range []string{"format switch", "metadata differs", "2 new tag(s)"} {
			if !strings.Contains(summary, want) {
				t.Errorf("Status summary %q missing %q", summary, want)
			}
		}
		if summary == sync.UpToDate {
			t.Fatalf("Status summary must not be up to date")
		}

		out.Reset()
		errBuf.Reset()
		if err := sync.Diff(context.Background(), docPath, api, testConfig(), "", false, &out, &errBuf); err != nil {
			t.Fatalf("Diff failed: %v", err)
		}
		if out.String() != "" {
			t.Fatalf("Diff must stay body-only, got %q", out.String())
		}
	})

	t.Run("new_entity_and_numeric_catalog_match_are_up_to_date", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		content := "---\nid: 51\nentity: experiments\nprofile: test\ntitle: Fresh Exp\ncategory: 1\nstatus: Running\ntags:\n- existing\n---\n\n"
		if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := sync.MarkCreated("https://e.example", "experiments", 51, docPath, 1); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/51"] = map[string]any{
			"id":             51,
			"title":          "Fresh Exp",
			"category":       json.Number("1"),
			"category_title": "Synthesis",
			"status":         json.Number("2"),
			"status_title":   "Running",
			"tags":           "existing",
			"content_type":   1,
			"body":           "",
		}

		var out, errBuf bytes.Buffer
		summary, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("Status failed: %v", err)
		}
		if summary != sync.UpToDate {
			t.Fatalf("Status summary = %q, want %q\nstdout:\n%s", summary, sync.UpToDate, out.String())
		}
		for _, forbidden := range []string{"metadata:", "tags +:"} {
			if strings.Contains(out.String(), forbidden) {
				t.Errorf("Status stdout unexpectedly contained %q:\n%s", forbidden, out.String())
			}
		}
	})

	t.Run("offline_with_base_and_unpushed_no_id", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "synced.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 52\nentity: experiments\nprofile: test\ntitle: Edited Offline\n---\n\nsame\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "52", map[string]any{
			"remote_base":  "same\n",
			"local_base":   "same\n",
			"meta_base":    map[string]any{"title": "Original"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.getErr = client.ConnectionError{Root: "https://e.example", Err: errors.New("offline")}

		var out, errBuf bytes.Buffer
		summary, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("offline Status failed: %v", err)
		}
		if summary != "remote unavailable (offline?)" {
			t.Fatalf("offline summary = %q, want remote unavailable (offline?)", summary)
		}
		if !strings.Contains(out.String(), "metadata: title\n") {
			t.Fatalf("offline Status should report edited metadata from meta_base:\n%s", out.String())
		}

		draftPath := filepath.Join(dir, "draft.md")
		if err := os.WriteFile(draftPath, []byte("---\ntitle: Draft\ncategory: Synthesis\ntags:\n- newtag\n---\n\nhello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		summary, err = sync.Status(context.Background(), draftPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("unpushed Status failed: %v", err)
		}
		if summary != "not pushed yet" {
			t.Fatalf("unpushed summary = %q, want not pushed yet", summary)
		}
		for _, forbidden := range []string{"metadata:", "tags +:"} {
			if strings.Contains(out.String(), forbidden) {
				t.Errorf("unpushed Status unexpectedly contained %q:\n%s", forbidden, out.String())
			}
		}
	})
}

func TestDateFrontmatterSync(t *testing.T) {
	t.Run("initial_push_sets_date_for_experiments_and_items", func(t *testing.T) {
		for _, entity := range []string{"experiments", "items"} {
			t.Run(entity, func(t *testing.T) {
				setIsolatedHome(t)
				dir := t.TempDir()
				docPath := filepath.Join(dir, "report.md")
				content := fmt.Sprintf("---\nentity: %s\ntitle: Dated\ndate: 2026-08-15\n---\n\nbody\n", entity)
				if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}

				api := newWriteFakeAPI()
				var out, errBuf bytes.Buffer
				if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{DryRun: true, WorkDir: dir}, &out, &errBuf); err != nil {
					t.Fatalf("dry-run Push failed: %v", err)
				}
				if !strings.Contains(out.String(), "date: 2026-08-15\n") {
					t.Fatalf("dry-run Push missing date line:\n%s", out.String())
				}

				out.Reset()
				errBuf.Reset()
				if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
					t.Fatalf("initial Push failed: %v", err)
				}
				if !strings.Contains(out.String(), "  date: 2026-08-15\n") {
					t.Fatalf("live Push stdout missing date line:\n%s", out.String())
				}
				if len(api.patches) != 1 || api.patches[0]["date"] != "2026-08-15" {
					t.Fatalf("expected initial PATCH with date=2026-08-15, got %+v", api.patches)
				}
				if got := api.entities[entity+"/42"]["date"]; got != "2026-08-15" {
					t.Fatalf("remote date = %v, want 2026-08-15", got)
				}

				saved, err := state.Load("https://e.example", entity, "42")
				if err != nil {
					t.Fatal(err)
				}
				mb, _ := saved["meta_base"].(map[string]any)
				if mb["date"] != "2026-08-15" {
					t.Fatalf("meta_base[date] = %v, want 2026-08-15", mb["date"])
				}

				out.Reset()
				errBuf.Reset()
				if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
					t.Fatalf("repeat Push failed: %v", err)
				}
				if len(api.patches) != 1 {
					t.Fatalf("repeat Push with unchanged date sent unexpected PATCH: %+v", api.patches)
				}
				if strings.Contains(out.String(), "  date:") {
					t.Fatalf("repeat Push should not print date line when unchanged:\n%s", out.String())
				}
			})
		}
	})

	t.Run("pull_omits_date_when_absent_and_three_way_merges_when_present", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()

		noDatePath := filepath.Join(dir, "nodate.md")
		if err := os.WriteFile(noDatePath, []byte("---\nid: 61\nentity: experiments\nprofile: test\ntitle: NoDate\n---\n\nold\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "61", map[string]any{
			"remote_base":  "old\n",
			"local_base":   "old\n",
			"meta_base":    map[string]any{"title": "NoDate"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/61"] = map[string]any{
			"id":           61,
			"title":        "NoDate",
			"date":         "2026-08-15",
			"body":         "new remote\n",
			"content_type": 2,
		}
		var out, errBuf bytes.Buffer
		if _, err := sync.Pull(context.Background(), noDatePath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		doc, err := sync.ReadDocument(noDatePath, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if doc.Meta.Has("date") {
			t.Fatalf("Pull must never inject date into document without date:, got %#v", doc.Meta.Values)
		}
		saved, _ := state.Load("https://e.example", "experiments", "61")
		if mb, _ := saved["meta_base"].(map[string]any); mb["date"] != nil {
			t.Fatalf("meta_base must not record date when document omitted date:, got %#v", mb)
		}

		withDatePath := filepath.Join(dir, "withdate.md")
		if err := os.WriteFile(withDatePath, []byte("---\nid: 62\nentity: experiments\nprofile: test\ntitle: WithDate\ndate: 2026-08-15\n---\n\nbody\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "62", map[string]any{
			"remote_base":  "body\n",
			"local_base":   "body\n",
			"meta_base":    map[string]any{"title": "WithDate", "date": "2026-08-15"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api.entities["experiments/62"] = map[string]any{
			"id":           62,
			"title":        "WithDate",
			"date":         "2026-09-01",
			"body":         "body\n",
			"content_type": 2,
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), withDatePath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Pull with date failed: %v", err)
		}
		doc, err = sync.ReadDocument(withDatePath, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if doc.Meta.Values["date"] != "2026-09-01" {
			t.Fatalf("Pull did not update unedited local date: got %#v, want 2026-09-01", doc.Meta.Values["date"])
		}

		if err := os.WriteFile(withDatePath, []byte("---\nid: 62\nentity: experiments\nprofile: test\ntitle: WithDate\ndate: 2026-08-20\n---\n\nbody\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		api.entities["experiments/62"]["date"] = "2026-10-10"
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), withDatePath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Pull with locally edited date failed: %v", err)
		}
		doc, err = sync.ReadDocument(withDatePath, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if doc.Meta.Values["date"] != "2026-08-20" {
			t.Fatalf("Pull overwrote locally edited date: got %#v, want 2026-08-20", doc.Meta.Values["date"])
		}
	})

	t.Run("opt_out_web_edit_pull_readd_original_date_pushes", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 63\nentity: experiments\nprofile: test\ntitle: OptOut\n---\n\nbody\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "63", map[string]any{
			"remote_base":  "body\n",
			"local_base":   "body\n",
			"meta_base":    map[string]any{"title": "OptOut", "date": "2026-08-15"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/63"] = map[string]any{
			"id":           63,
			"title":        "OptOut",
			"date":         "2026-09-01",
			"body":         "body\n",
			"content_type": 2,
		}

		var out, errBuf bytes.Buffer
		if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
			t.Fatalf("Pull after opt-out failed: %v", err)
		}
		doc, err := sync.ReadDocument(docPath, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if doc.Meta.Has("date") {
			t.Fatalf("Pull must not re-add deleted date: %#v", doc.Meta.Values)
		}
		saved, _ := state.Load("https://e.example", "experiments", "63")
		if mb, _ := saved["meta_base"].(map[string]any); mb["date"] != nil {
			t.Fatalf("Pull after opt-out must clear meta_base[date], got %#v", mb)
		}

		if err := os.WriteFile(docPath, []byte("---\nid: 63\nentity: experiments\nprofile: test\ntitle: OptOut\ndate: 2026-08-15\n---\n\nbody\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		summary, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("Status after re-adding original date failed: %v", err)
		}
		if !strings.Contains(out.String(), "metadata: date\n") || !strings.Contains(summary, "metadata differs") {
			t.Fatalf("Status should report date diff after re-adding original date: summary=%q stdout=%q", summary, out.String())
		}

		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{DryRun: true, WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("dry-run Push failed: %v", err)
		}
		if !strings.Contains(out.String(), "date: 2026-08-15\n") {
			t.Fatalf("dry-run Push missing date line:\n%s", out.String())
		}

		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push after re-adding original date failed: %v", err)
		}
		if len(api.patches) != 1 || api.patches[0]["date"] != "2026-08-15" {
			t.Fatalf("Push must send re-added original date, got patches=%+v", api.patches)
		}
		if !strings.Contains(out.String(), "  date: 2026-08-15\n") {
			t.Fatalf("live Push stdout missing date line:\n%s", out.String())
		}
	})

	t.Run("second_machine_no_base_refuses_when_date_differs", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 64\nentity: experiments\nprofile: test\ntitle: Same\ndate: 2026-08-15\n---\n\nsame body\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/64"] = map[string]any{
			"id":           64,
			"title":        "Same",
			"date":         "2026-09-01",
			"body":         "same body\n",
			"content_type": 2,
		}

		var out, errBuf bytes.Buffer
		_, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "base unavailable on this machine") {
			t.Fatalf("second machine Push must refuse when date differs without base, got: %v", err)
		}
		if len(api.patches) != 0 {
			t.Fatalf("refused Push must not PATCH remote: %+v", api.patches)
		}

		api.entities["experiments/64"]["date"] = "2026-08-15"
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{DryRun: true, WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("dry-run Push on matching date failed: %v", err)
		}
		if strings.Contains(out.String(), "date:") {
			t.Fatalf("dry-run Push should not print date when it already matches remote:\n%s", out.String())
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("second machine Push should adopt when date matches remote: %v", err)
		}
		if len(api.patches) != 0 {
			t.Fatalf("adopted Push with matching date must not PATCH: %+v", api.patches)
		}
	})

	t.Run("status_offline_reports_edited_date", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 65\nentity: experiments\nprofile: test\ntitle: Same\ndate: 2026-08-20\n---\n\nsame\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := state.Save("https://e.example", "experiments", "65", map[string]any{
			"remote_base":  "same\n",
			"local_base":   "same\n",
			"meta_base":    map[string]any{"title": "Same", "date": "2026-08-15"},
			"content_type": 2,
		}); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.getErr = client.ConnectionError{Root: "https://e.example", Err: errors.New("offline")}

		var out, errBuf bytes.Buffer
		summary, err := sync.Status(context.Background(), docPath, api, testConfig(), "", &out, &errBuf)
		if err != nil {
			t.Fatalf("offline Status failed: %v", err)
		}
		if summary != "remote unavailable (offline?)" {
			t.Fatalf("summary = %q, want remote unavailable (offline?)", summary)
		}
		if !strings.Contains(out.String(), "metadata: date\n") {
			t.Fatalf("offline Status missing metadata: date:\n%s", out.String())
		}
	})
}
