package sync_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/sync"
	"github.com/youthesame/elport/internal/transclude"
)

func sha256Extra(content []byte) map[string]any {
	sum := sha256.Sum256(content)
	return map[string]any{"hash_algorithm": "sha256", "hash": hex.EncodeToString(sum[:])}
}

func TestPullDocumentVerifiesAgainstExecutionTimeRawBytes(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	crlf := "---\r\nid: 23\r\nentity: experiments\r\nprofile: test\r\n---\r\n\r\nbase\r\n"
	if err := os.WriteFile(docPath, []byte(crlf), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "23", map[string]any{
		"remote_base": "base\n",
		"local_base":  "base\n",
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := sync.ReadDocument(docPath, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if doc.Path != docPath {
		t.Fatalf("Document must keep the path it was read from: %q", doc.Path)
	}
	lf := strings.ReplaceAll(crlf, "\r\n", "\n")
	if err := os.WriteFile(docPath, []byte(lf), 0o644); err != nil {
		t.Fatal(err)
	}

	api := newWriteFakeAPI()
	api.entities["experiments/23"] = map[string]any{"body": "web edit\n", "content_type": 2}
	var out, errBuf bytes.Buffer
	_, err = sync.PullDocument(context.Background(), doc, api, testConfig(), "", &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "local document changed during pull") {
		t.Fatalf("pull must compare the exact bytes read at load time (CRLF→LF rewrite), got: %v", err)
	}
	if got, _ := os.ReadFile(docPath); string(got) != lf {
		t.Fatalf("local edit was overwritten: %q", got)
	}
	if saved, _ := state.Load("https://e.example", "experiments", "23"); saved["remote_base"] != "base\n" {
		t.Fatalf("state base must not advance after aborted pull: %v", saved)
	}
}

func TestPullDocumentRefusesDocumentNotReadFromDisk(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	content := "---\nid: 23\nentity: experiments\nprofile: test\n---\n\nbase\n"
	if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	api.entities["experiments/23"] = map[string]any{"body": "web edit\n", "content_type": 2}
	doc := &sync.Document{Path: docPath, Entity: "experiments", ID: 23, HasID: true, Body: "base\n"}
	var out, errBuf bytes.Buffer
	if _, err := sync.PullDocument(context.Background(), doc, api, testConfig(), "", &out, &errBuf); err == nil {
		t.Fatal("pull must refuse a Document without execution-time raw bytes")
	}
	if len(api.calls) != 0 {
		t.Fatalf("refusal must happen before any API call: %v", api.calls)
	}
	if got, _ := os.ReadFile(docPath); string(got) != content {
		t.Fatalf("Document must stay untouched: %q", got)
	}
}

func TestPushDocumentExposesCreatedIDWhenALaterStepFails(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\ntitle: New\n---\n\nhello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := sync.ReadDocument(docPath, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	api.failPatchOnce = true
	var out, errBuf bytes.Buffer
	if _, err := sync.PushDocument(context.Background(), doc, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf); err == nil {
		t.Fatal("push must fail when the body PATCH fails")
	}
	if !doc.HasID || doc.ID != 42 || doc.Entity != "experiments" {
		t.Fatalf("Document must carry the persisted id after a partial push: %+v", doc)
	}
	if got, _ := os.ReadFile(docPath); !strings.Contains(string(got), "id: 42") {
		t.Fatalf("id must be written to the Document: %q", got)
	}
}

func TestPushDocumentRefusesConcurrentModificationBeforeLock(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	initial := "---\nid: 23\nentity: experiments\nprofile: test\n---\n\nv1\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "23", map[string]any{
		"remote_base": "v1\n",
		"local_base":  "v1\n",
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := sync.ReadDocument(docPath, testConfig())
	if err != nil {
		t.Fatal(err)
	}

	unlock, err := state.Lock("https://e.example", "experiments", "23")
	if err != nil {
		t.Fatal(err)
	}
	api := newWriteFakeAPI()
	api.entities["experiments/23"] = map[string]any{"body": "v2-from-pull\n", "content_type": 2, "userid": 1, "team": 7}

	errCh := make(chan error, 1)
	go func() {
		var out, errBuf bytes.Buffer
		_, perr := sync.PushDocument(context.Background(), doc, api, testConfig(), sync.PushOptions{WorkDir: dir}, &out, &errBuf)
		errCh <- perr
	}()

	time.Sleep(25 * time.Millisecond)
	updated := "---\nid: 23\nentity: experiments\nprofile: test\n---\n\nv2-from-pull\n"
	if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()

	pushErr := <-errCh
	if pushErr == nil || !strings.Contains(pushErr.Error(), "local document changed during push") {
		t.Fatalf("expected post-lock local document changed error, got: %v", pushErr)
	}
	if len(api.calls) != 0 {
		t.Fatalf("PushDocument must fail before any API calls when local file changed, got calls=%v", api.calls)
	}
	if got, _ := os.ReadFile(docPath); string(got) != updated {
		t.Fatalf("concurrent update to docPath was overwritten: %q", got)
	}
}

func TestDuplicateHiddenUploadsAreAlwaysBlocked(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 31\nentity: experiments\nprofile: test\n---\n\nold\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "experiments", "31", map[string]any{
		"remote_base": "old\n",
		"local_base":  "old\n",
	}); err != nil {
		t.Fatal(err)
	}

	synthetic := transclude.Upload{ID: 12, RealName: ".env", ElportName: "-12.env"}
	if !sync.IsHiddenUpload(synthetic) {
		t.Fatalf("IsHiddenUpload must treat pre-disambiguation dot-prefixed RealName as hidden: %+v", synthetic)
	}

	named := transclude.NameUploads([]transclude.Upload{
		{ID: 11, RealName: ".env", LongName: "aa/11.env", Storage: 1},
		{ID: 12, RealName: ".env", LongName: "bb/12.env", Storage: 1},
		{ID: 13, RealName: "ok.txt", LongName: "cc/13.txt", Storage: 1},
	})
	rev := sync.ReversibleUploads(named)
	if len(rev) != 1 || rev[0].ID != 13 {
		t.Fatalf("ReversibleUploads must exclude duplicate hidden uploads, got %+v", rev)
	}

	api := newWriteFakeAPI()
	env1 := []byte("SECRET=1\n")
	env2 := []byte("SECRET=2\n")
	okBytes := []byte("hello\n")
	api.downloads[11] = env1
	api.downloads[12] = env2
	api.downloads[13] = okBytes
	upEntries := []map[string]any{
		{"id": 11, "real_name": ".env", "long_name": "aa/11.env", "storage": 1, "hash_algorithm": "sha256", "hash": sha256Extra(env1)["hash"]},
		{"id": 12, "real_name": ".env", "long_name": "bb/12.env", "storage": 1, "hash_algorithm": "sha256", "hash": sha256Extra(env2)["hash"]},
		{"id": 13, "real_name": "ok.txt", "long_name": "cc/13.txt", "storage": 1, "hash_algorithm": "sha256", "hash": sha256Extra(okBytes)["hash"]},
	}
	api.uploads["experiments/31"] = upEntries
	api.entities["experiments/31"] = map[string]any{
		"id":           31,
		"content_type": 2,
		"body":         "[e1](app/download.php?f=aa/11.env&name=.env&storage=1) [e2](app/download.php?f=bb/12.env&name=.env&storage=1) [ok](app/download.php?f=cc/13.txt&name=ok.txt&storage=1)\n",
		"uploads":      []any{upEntries[0], upEntries[1], upEntries[2]},
	}

	remote := &sync.Remote{API: api, Entity: "experiments", ID: 31, BaseURL: "https://e.example"}
	placeDir := t.TempDir()
	var errBuf bytes.Buffer
	if _, err := sync.PlaceAttachments(context.Background(), placeDir, remote, append([]transclude.Upload{synthetic}, named...), ".remote", &errBuf); err != nil {
		t.Fatalf("PlaceAttachments: %v", err)
	}
	for _, forbidden := range []string{".env", ".env-12", "-12.env"} {
		if _, err := os.Stat(filepath.Join(placeDir, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("PlaceAttachments must not write hidden file %s", forbidden)
		}
	}
	if _, err := os.Stat(filepath.Join(placeDir, "ok.txt")); err != nil {
		t.Fatalf("PlaceAttachments did not write ok.txt: %v", err)
	}

	var out bytes.Buffer
	errBuf.Reset()
	if _, err := sync.Pull(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	for _, forbidden := range []string{".env", ".env-12", "-12.env"} {
		if _, err := os.Stat(filepath.Join(dir, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("Pull must not write hidden file %s", forbidden)
		}
	}

	out.Reset()
	errBuf.Reset()
	if _, err := sync.Fetch(context.Background(), docPath, api, testConfig(), "", &out, &errBuf); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	for _, forbidden := range []string{".env", ".env-12", "-12.env"} {
		if _, err := os.Stat(filepath.Join(dir, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("Fetch must not write hidden file %s", forbidden)
		}
	}
}

func TestMergeDocumentUsesPreloadedDocument(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "report.md")
	if err := os.WriteFile(docPath, []byte("---\nid: 23\nprofile: test\n---\n\nmerged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sync.BaseSidecarPath(docPath), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sync.SidecarPath(docPath), []byte("---\nid: 23\n---\n\nremote\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save("https://e.example", "items", "23", map[string]any{
		"remote_base":    "base\n",
		"local_base":     "base\n",
		"pending_remote": "remote\n",
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := sync.ReadDocument(docPath, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	doc.Entity = "items"
	if err := os.WriteFile(docPath, []byte("---\n[\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := sync.MergeDocument(context.Background(), doc, testConfig(), "", true, &out); err != nil {
		t.Fatalf("MergeDocument: %v", err)
	}
	saved, err := state.Load("https://e.example", "items", "23")
	if err != nil || saved["remote_base"] != "remote\n" {
		t.Fatalf("MergeDocument must use preloaded Document entity (items/23), got saved=%v err=%v", saved, err)
	}
}

func TestUploadIndexMatch(t *testing.T) {
	dir := t.TempDir()
	local := []byte("PNGDATA")
	figPath := filepath.Join(dir, "fig.png")
	if err := os.WriteFile(figPath, local, 0o644); err != nil {
		t.Fatal(err)
	}
	fig2Path := filepath.Join(dir, "fig-2.png")
	if err := os.WriteFile(fig2Path, local, 0o644); err != nil {
		t.Fatal(err)
	}
	same := sha256Extra(local)
	other := sha256Extra([]byte("other"))
	byElportName := transclude.Upload{ID: 3, RealName: "renamed.png", ElportName: "fig.png", Extra: same}
	byRealName := transclude.Upload{ID: 2, RealName: "fig.png", ElportName: "fig-2.png", Extra: same}
	mismatch := transclude.Upload{ID: 1, RealName: "fig.png", ElportName: "fig.png", Extra: other}
	duplicate := transclude.Upload{ID: 4, RealName: "fig.png", ElportName: "fig.png", Extra: same}
	noHash := transclude.Upload{ID: 5, RealName: "fig.png", Extra: map[string]any{"hash_algorithm": "md5", "hash": "abc"}}

	if idx := sync.IndexUploads([]transclude.Upload{mismatch}); len(idx["fig.png"]) != 1 {
		t.Fatalf("an upload whose two names are equal must be indexed once: %v", idx)
	}
	cases := []struct {
		name    string
		path    string
		uploads []transclude.Upload
		wantID  int
	}{
		{"UploadName alias first", figPath, []transclude.Upload{byElportName, byRealName}, 3},
		{"SafeName(RealName) alias first", figPath, []transclude.Upload{byRealName, byElportName}, 2},
		{"duplicate names skip hash mismatch", figPath, []transclude.Upload{noHash, mismatch, duplicate, byElportName}, 4},
		{"UploadName differs from RealName", fig2Path, []transclude.Upload{byElportName, byRealName}, 2},
		{"no hash candidate never matches", figPath, []transclude.Upload{noHash}, 0},
		{"no same-name candidate", filepath.Join(dir, "none.png"), []transclude.Upload{byRealName}, 0},
		{"unreadable local file", filepath.Join(dir, "missing", "fig.png"), []transclude.Upload{byRealName}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := sync.IndexUploads(tc.uploads).Match(tc.path)
			if ok != (tc.wantID != 0) || got.ID != tc.wantID {
				t.Fatalf("Match = (%d, %v), want id %d", got.ID, ok, tc.wantID)
			}
		})
	}
}

func BenchmarkUploadIndexMatch(b *testing.B) {
	dir := b.TempDir()
	const nUploads, nFiles = 2000, 200
	uploads := make([]transclude.Upload, 0, nUploads)
	var paths []string
	for i := range nUploads {
		name := fmt.Sprintf("file-%04d.dat", i)
		content := []byte(name)
		uploads = append(uploads, transclude.Upload{ID: i + 1, RealName: name, Extra: sha256Extra(content)})
		if i%(nUploads/nFiles) == 0 {
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, content, 0o644); err != nil {
				b.Fatal(err)
			}
			paths = append(paths, p)
		}
	}
	uploads = transclude.NameUploads(uploads)
	for b.Loop() {
		idx := sync.IndexUploads(uploads)
		for _, p := range paths {
			if _, ok := idx.Match(p); !ok {
				b.Fatal("expected match")
			}
		}
	}
}
