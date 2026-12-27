package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/cli"
	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/state"
)

func TestDirectoryNameMatchesPython(t *testing.T) {
	cases := []struct {
		title string
		want  string
	}{
		{"CRISPR滴定実験", "42-CRISPR滴定実験"},
		{`a/b\c:d*e?f"g<h>i|j`, "42-a_b_c_d_e_f_g_h_i_j"},
		{"..hidden ", "42-hidden"},
		{"", "42"},
		{strings.Repeat("x", 80), "42-" + strings.Repeat("x", 50)},
		{"ｶﾞ", "42-ｶﾞ"},
		{"カ\u3099", "42-ガ"},
	}
	for _, tc := range cases {
		if got := cli.DirectoryName(42, tc.title); got != tc.want {
			t.Errorf("DirectoryName(42, %q) = %q, want %q", tc.title, got, tc.want)
		}
	}
}

func TestCLINewCloneAllAndPushPullMergeFlow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	entities := map[string]map[string]any{
		"experiments/10": {
			"id":             10,
			"title":          "Markdown Note",
			"body":           "hello markdown\n",
			"content_type":   2,
			"category_title": "Assay",
			"tags":           "alpha|beta",
			"canread_base":   30,
			"canwrite_base":  10,
			"userid":         1,
			"team":           7,
		},
		"experiments/11": {
			"id":           11,
			"title":        "HTML Note",
			"body":         "<p>Rich text</p>",
			"content_type": 1,
			"userid":       1,
			"team":         7,
		},
	}
	nextID := 50
	failNextGet := false

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"userid": 1, "team": 7})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"elabftw_version": "5.1.0"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/experiments":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := nextID
			nextID++
			key := "experiments/" + strconvItoa(id)
			ct := 1
			if v, ok := body["content_type"].(float64); ok && (int(v) == 1 || int(v) == 2) {
				ct = int(v)
			}
			entities[key] = map[string]any{
				"id":           id,
				"title":        body["title"],
				"body":         "",
				"content_type": ct,
				"userid":       1,
				"team":         7,
				"sharelink":    "https://example.invalid/e/" + strconvItoa(id),
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{entities["experiments/10"], entities["experiments/11"]})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v2/experiments/") && strings.HasSuffix(r.URL.Path, "/uploads"):
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v2/experiments/"):
			if failNextGet {
				failNextGet = false
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"get boom"}`))
				return
			}
			key := strings.TrimPrefix(r.URL.Path, "/api/v2/")
			if doc, ok := entities[key]; ok {
				_ = json.NewEncoder(w).Encode(doc)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v2/experiments/"):
			key := strings.TrimPrefix(r.URL.Path, "/api/v2/")
			var patch map[string]any
			_ = json.NewDecoder(r.Body).Decode(&patch)
			doc := entities[key]
			for k, v := range patch {
				doc[k] = v
			}
			_ = json.NewEncoder(w).Encode(doc)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	env := cli.Env{
		WorkDir:    t.TempDir(),
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	newDir := t.TempDir()
	newDoc := filepath.Join(newDir, "report.md")
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"new", "Fresh Assay", "-o", newDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("new failed (code %d): stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "created experiments/50:") {
		t.Fatalf("unexpected new stdout: %q", out.String())
	}
	raw, err := os.ReadFile(newDoc)
	if err != nil {
		t.Fatal(err)
	}
	meta, _, err := frontmatter.Parse(string(raw))
	if err != nil || meta.Values["id"] != 50 {
		t.Fatalf("expected id=50 in new doc, got %+v err=%v", meta, err)
	}

	failNextGet = true
	newDoc2 := filepath.Join(newDir, "second.md")
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"new", "Flaky", "-o", newDoc2}, nil, &out, &errBuf, env)
	if code != cli.ExitError {
		t.Fatalf("expected error on GET failure, got %d", code)
	}
	saved51, err := state.Load(srv.URL, "experiments", "51")
	if err != nil || saved51 == nil || saved51["pending_create"] != true {
		t.Fatalf("expected resumable pending_create state for 51, got %v err=%v", saved51, err)
	}

	backupDir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", backupDir}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("clone --all failed (code %d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	mdPath := filepath.Join(backupDir, "experiments", "10-Markdown Note", "report.md")
	htmlPath := filepath.Join(backupDir, "experiments", "11-HTML Note", "report.md")
	if _, err := os.Stat(mdPath); err != nil {
		t.Fatalf("cloned markdown doc missing: %v", err)
	}
	htmlBytes, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatalf("html working copy missing: %v", err)
	}
	htmlMeta, htmlBody, err := frontmatter.Parse(string(htmlBytes))
	if err != nil || htmlMeta.Values["id"] != 11 || htmlMeta.Has("format") || htmlBody != "Rich text\n" {
		t.Fatalf("html working copy unexpected: meta=%+v body=%q err=%v", htmlMeta, htmlBody, err)
	}

	dupDoc := filepath.Join(t.TempDir(), "dup.md")
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "10", "-o", dupDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitError || !strings.Contains(errBuf.String(), "already has a working copy") {
		t.Fatalf("expected working copy refusal, code=%d stderr=%q", code, errBuf.String())
	}
	if _, err := os.Stat(dupDoc); !os.IsNotExist(err) {
		t.Fatalf("dup doc should not exist")
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledDoc := filepath.Join(t.TempDir(), "cancelled.md")
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(cancelCtx, []string{"clone", "11", "-o", cancelledDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitError {
		t.Fatalf("expected error on cancelled context, got %d", code)
	}
	if _, err := os.Stat(cancelledDoc); !os.IsNotExist(err) {
		t.Fatalf("cancelled clone stub was not cleaned up")
	}
}

func strconvItoa(n int) string {
	return json.Number(string([]byte{byte('0' + n/10), byte('0' + n%10)})).String()
}

func TestCloneAllDoesNotDeleteConcurrentProcessDirectory(t *testing.T) {

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	backupDir := t.TempDir()
	otherDir := filepath.Join(backupDir, "experiments", "10-Race Note")
	otherDoc := filepath.Join(otherDir, "report.md")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}

			_ = os.MkdirAll(otherDir, 0o755)
			_ = os.WriteFile(otherDoc, []byte("precious concurrent work"), 0o644)
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 10, "title": "Race Note"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	env := cli.Env{
		WorkDir:    t.TempDir(),
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"clone", "--all", backupDir}, nil, &out, &errBuf, env)
	if code != cli.ExitError {
		t.Fatalf("expected failure for racing directory, got code=%d stdout=%q", code, out.String())
	}
	got, err := os.ReadFile(otherDoc)
	if err != nil || string(got) != "precious concurrent work" {
		t.Fatalf("concurrent process file was deleted or modified: content=%q err=%v", got, err)
	}
}

func TestCLINewPreservesConcurrentLocalEdit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	work := t.TempDir()
	outDoc := filepath.Join(work, "report.md")
	edited := "---\ntitle: Draft\nentity: experiments\nprofile: env\n---\n\nuser text written during POST\n"

	postCount := 0
	patchCount := 0
	patchedBody := ""
	remoteEntity := map[string]any{
		"id":           50,
		"title":        "Draft",
		"body":         "",
		"content_type": 1,
		"userid":       1,
		"team":         7,
		"uploads":      []any{},
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/experiments":
			postCount++
			if err := os.WriteFile(outDoc, []byte(edited), 0o644); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 50})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/50":
			_ = json.NewEncoder(w).Encode(remoteEntity)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/50/uploads":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/experiments/50":
			patchCount++
			var patch map[string]any
			_ = json.NewDecoder(r.Body).Decode(&patch)
			for k, v := range patch {
				remoteEntity[k] = v
			}
			if b, ok := patch["body"].(string); ok {
				patchedBody = b
			}
			_ = json.NewEncoder(w).Encode(remoteEntity)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	env := cli.Env{
		WorkDir:    work,
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"new", "Draft", "-o", outDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitError {
		t.Fatalf("expected error on concurrent edit during new, got code=%d stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	wantErr := "created experiments/50, but report.md changed during new, so the id was not written to it"
	if !strings.Contains(errBuf.String(), wantErr) {
		t.Fatalf("stderr = %q, want substring %q", errBuf.String(), wantErr)
	}
	got, err := os.ReadFile(outDoc)
	if err != nil || string(got) != edited {
		t.Fatalf("user edit was clobbered: got=%q err=%v", string(got), err)
	}
	saved, err := state.Load(srv.URL, "experiments", "50")
	if err != nil || saved == nil || saved["pending_create"] != true {
		t.Fatalf("expected pending_create state for 50, got saved=%v err=%v", saved, err)
	}

	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"push", outDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitError || !strings.Contains(errBuf.String(), "id: 50") {
		t.Fatalf("push without id must be refused by CheckTrackedPath mentioning id: 50, got code=%d stderr=%q", code, errBuf.String())
	}
	if postCount != 1 {
		t.Fatalf("push without id created a duplicate entity: postCount=%d, want 1", postCount)
	}

	withID := "---\nid: 50\ntitle: Draft\nentity: experiments\nprofile: env\n---\n\nuser text written during POST\n"
	if err := os.WriteFile(outDoc, []byte(withID), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"push", outDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("push after restoring id: 50 failed: code=%d stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	if postCount != 1 || patchCount != 1 {
		t.Fatalf("unexpected request counts: postCount=%d patchCount=%d, want 1 and 1", postCount, patchCount)
	}
	if !strings.Contains(patchedBody, "user text written during POST") {
		t.Fatalf("patched body = %q, want user text", patchedBody)
	}
}

func TestCLINewOfflineStatusNoFalseTitleDiff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/experiments":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 50})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/50":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           50,
				"title":        "Fresh Assay",
				"body":         "",
				"content_type": 1,
				"userid":       1,
				"team":         7,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	closed := false
	defer func() {
		if !closed {
			srv.Close()
		}
	}()

	work := t.TempDir()
	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	env := cli.Env{
		WorkDir:    work,
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	outDoc := filepath.Join(work, "report.md")
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"new", "Fresh Assay", "-o", outDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("new failed (code=%d): stderr=%q", code, errBuf.String())
	}

	saved, err := state.Load(srv.URL, "experiments", "50")
	if err != nil || saved == nil {
		t.Fatalf("state load failed: saved=%v err=%v", saved, err)
	}
	metaBase, _ := saved["meta_base"].(map[string]any)
	if metaBase["title"] != "Fresh Assay" {
		t.Fatalf("saved meta_base = %#v, want title Fresh Assay", metaBase)
	}

	srv.Close()
	closed = true

	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"status", outDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("offline status failed (code=%d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	statusOut := out.String()
	if !strings.Contains(statusOut, "remote: unavailable (offline?)") {
		t.Fatalf("expected offline status output, got:\n%s", statusOut)
	}
	if strings.Contains(statusOut, "metadata: title") {
		t.Fatalf("offline status immediately after new must not report metadata: title:\n%s", statusOut)
	}

	raw, err := os.ReadFile(outDoc)
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.Replace(string(raw), "title: Fresh Assay", "title: Renamed Assay", 1)
	if err := os.WriteFile(outDoc, []byte(renamed), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"status", outDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("offline status after title edit failed (code=%d): stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "metadata: title") {
		t.Fatalf("offline status after editing title should report metadata: title, got:\n%s", out.String())
	}
}

func TestCLIClonePreservesConcurrentEditOnFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	work := t.TempDir()
	singleDoc := filepath.Join(work, "single.md")
	singleEdited := "---\nid: 10\nentity: experiments\nprofile: env\n---\n\nconcurrent single edit\n"

	backupDir := t.TempDir()
	dir20 := filepath.Join(backupDir, "experiments", "20-Concurrent Clone")
	doc20 := filepath.Join(dir20, "report.md")
	edited20 := "---\nid: 20\nentity: experiments\nprofile: env\n---\n\nconcurrent clone all edit\n"

	dir21 := filepath.Join(backupDir, "experiments", "21-Sibling File")
	doc21 := filepath.Join(dir21, "report.md")
	sibling21 := filepath.Join(dir21, "notes.txt")

	dir22 := filepath.Join(backupDir, "experiments", "22-Empty Fail")
	doc22 := filepath.Join(dir22, "report.md")
	failBatch := true

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 20, "title": "Concurrent Clone"},
				{"id": 21, "title": "Sibling File"},
				{"id": 22, "title": "Empty Fail"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/10":
			_ = os.WriteFile(singleDoc, []byte(singleEdited), 0o644)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"pull boom"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/20":
			if failBatch {
				_ = os.WriteFile(doc20, []byte(edited20), 0o644)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"pull boom"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 20, "title": "Concurrent Clone", "body": "v20\n", "content_type": 2, "uploads": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/21":
			if failBatch {
				_ = os.WriteFile(sibling21, []byte("keep sibling"), 0o644)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"pull boom"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 21, "title": "Sibling File", "body": "v21\n", "content_type": 2, "uploads": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/22":
			if failBatch {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"pull boom"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 22, "title": "Empty Fail", "body": "v22\n", "content_type": 2, "uploads": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	env := cli.Env{
		WorkDir:    work,
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"clone", "10", "-o", singleDoc}, nil, &out, &errBuf, env)
	if code != cli.ExitError {
		t.Fatalf("expected clone 10 failure, got code=%d", code)
	}
	got, err := os.ReadFile(singleDoc)
	if err != nil || string(got) != singleEdited {
		t.Fatalf("concurrent edit on failed clone was lost: got=%q err=%v", string(got), err)
	}

	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", backupDir}, nil, &out, &errBuf, env)
	if code != cli.ExitError {
		t.Fatalf("expected clone --all failure, got code=%d stdout=%q", code, out.String())
	}
	got20, err := os.ReadFile(doc20)
	if err != nil || string(got20) != edited20 {
		t.Fatalf("concurrent edit on failed clone --all was lost: got=%q err=%v", string(got20), err)
	}
	gotSib, err := os.ReadFile(sibling21)
	if err != nil || string(gotSib) != "keep sibling" {
		t.Fatalf("sibling file in failed clone --all directory was lost: got=%q err=%v", string(gotSib), err)
	}
	if _, err := os.Stat(doc21); !os.IsNotExist(err) {
		t.Fatalf("untouched stub doc21 should be cleaned up, err=%v", err)
	}
	if _, err := os.Stat(dir22); !os.IsNotExist(err) {
		t.Fatalf("empty failed clone --all directory should be removed, err=%v", err)
	}

	failBatch = false
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", backupDir}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("retry clone --all failed (code=%d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	if got20, err := os.ReadFile(doc20); err != nil || string(got20) != edited20 {
		t.Fatalf("retry clone --all overwrote doc20: got=%q err=%v", string(got20), err)
	}
	if gotSib, err := os.ReadFile(sibling21); err != nil || string(gotSib) != "keep sibling" {
		t.Fatalf("retry clone --all lost sibling21: got=%q err=%v", string(gotSib), err)
	}
	if got21, err := os.ReadFile(doc21); err != nil || !strings.Contains(string(got21), "v21\n") {
		t.Fatalf("retry clone --all did not complete incomplete dir21: got=%q err=%v", string(got21), err)
	}
	if got22, err := os.ReadFile(doc22); err != nil || !strings.Contains(string(got22), "v22\n") {
		t.Fatalf("retry clone --all did not clone entity 22: got=%q err=%v", string(got22), err)
	}
}

func TestCLICloneRespectsConfiguredEntity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	var seenPaths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/items/10":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "title": "Reagent", "body": "item body\n", "content_type": 2, "uploads": []any{}})
		case "/api/v2/experiments/10":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "title": "Exp", "body": "exp body\n", "content_type": 2, "uploads": []any{}})
		case "/api/v2/items/10/uploads", "/api/v2/experiments/10/uploads":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")

	itemsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(itemsDir, ".elport.toml"), []byte("entity = \"items\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := cli.Env{
		WorkDir:    itemsDir,
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	itemOut := filepath.Join(itemsDir, "item.md")
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"clone", "10", "-o", itemOut}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("clone with configured entity=items failed (code=%d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	raw, err := os.ReadFile(itemOut)
	if err != nil {
		t.Fatal(err)
	}
	meta, body, err := frontmatter.Parse(string(raw))
	if err != nil || meta.Values["entity"] != "items" || meta.Values["id"] != 10 || body != "item body\n" {
		t.Fatalf("cloned item unexpected: meta=%+v body=%q err=%v", meta, body, err)
	}

	expOut := filepath.Join(itemsDir, "exp.md")
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--entity", "experiments", "10", "-o", expOut}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("clone with explicit --entity experiments failed (code=%d): stderr=%q", code, errBuf.String())
	}
	raw, err = os.ReadFile(expOut)
	if err != nil {
		t.Fatal(err)
	}
	meta, body, err = frontmatter.Parse(string(raw))
	if err != nil || meta.Values["entity"] != "experiments" || body != "exp body\n" {
		t.Fatalf("cloned experiment unexpected: meta=%+v body=%q err=%v", meta, body, err)
	}

	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, ".elport.toml"), []byte("entity = \"bogus\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	badEnv := cli.Env{
		WorkDir:    badDir,
		ClientOpts: env.ClientOpts,
	}
	beforeCalls := len(seenPaths)
	badOut := filepath.Join(badDir, "bad.md")
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "10", "-o", badOut}, nil, &out, &errBuf, badEnv)
	if code != cli.ExitError || !strings.Contains(errBuf.String(), "entity must be one of: experiments, items") {
		t.Fatalf("expected invalid configured entity error, got code=%d stderr=%q", code, errBuf.String())
	}
	if len(seenPaths) != beforeCalls {
		t.Fatalf("invalid configured entity must not hit server: %v", seenPaths[beforeCalls:])
	}
	if _, err := os.Stat(badOut); !os.IsNotExist(err) {
		t.Fatalf("bad output should not exist")
	}
}

func TestCLICloneMissingWorkingCopyDiagnostics(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 10, "title": "Gone Note"},
				{"id": 11, "title": "Live Note"},
				{"id": 12, "title": "Fresh Note"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/12":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 12, "title": "Fresh Note", "body": "fresh\n", "content_type": 2, "uploads": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/12/uploads":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	work := t.TempDir()
	env := cli.Env{
		WorkDir:    work,
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	missingPath := filepath.Join(work, "deleted", "report.md")
	if err := state.Save(srv.URL, "experiments", "10", map[string]any{"path": missingPath, "local_base": "old\n"}); err != nil {
		t.Fatal(err)
	}
	base10, err := state.Path(srv.URL, "experiments", "10")
	if err != nil {
		t.Fatal(err)
	}

	existingPath := filepath.Join(work, "live", "report.md")
	if err := os.MkdirAll(filepath.Dir(existingPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingPath, []byte("---\nid: 11\n---\n\nlive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(srv.URL, "experiments", "11", map[string]any{"path": existingPath, "local_base": "live\n"}); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	out10 := filepath.Join(t.TempDir(), "re10.md")
	code := cli.RunWithEnv(context.Background(), []string{"clone", "10", "-o", out10}, nil, &out, &errBuf, env)
	want10 := "experiments/10 was tracked at " + missingPath + " (no longer found on disk); if moved, work there, or delete its base to start over: " + base10
	if code != cli.ExitError || !strings.Contains(errBuf.String(), want10) {
		t.Fatalf("single clone missing path: code=%d stderr=%q want=%q", code, errBuf.String(), want10)
	}
	if _, err := os.Stat(base10); err != nil {
		t.Fatalf("state file must not be auto-deleted: %v", err)
	}
	if _, err := os.Stat(out10); !os.IsNotExist(err) {
		t.Fatalf("re10.md must not be created")
	}

	out.Reset()
	errBuf.Reset()
	out11 := filepath.Join(t.TempDir(), "re11.md")
	code = cli.RunWithEnv(context.Background(), []string{"clone", "11", "-o", out11}, nil, &out, &errBuf, env)
	if code != cli.ExitError || !strings.Contains(errBuf.String(), "experiments/11 already has a working copy at "+existingPath) {
		t.Fatalf("single clone existing path: code=%d stderr=%q", code, errBuf.String())
	}

	backupDir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", backupDir}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("clone --all: code=%d stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	stdout := out.String()
	wantLine10 := "! experiments/10  missing working copy at " + missingPath + " (if moved, work there, or delete base to re-clone: " + base10 + ")\n"
	wantLine11 := "· experiments/11  working copy at " + existingPath + "\n"
	if !strings.Contains(stdout, wantLine10) {
		t.Fatalf("clone --all missing diagnostic line:\ngot:\n%s\nwant substring:\n%s", stdout, wantLine10)
	}
	if !strings.Contains(stdout, wantLine11) {
		t.Fatalf("clone --all missing existing working copy line:\ngot:\n%s\nwant substring:\n%s", stdout, wantLine11)
	}
	if !strings.Contains(stdout, "1 done, 1 up to date, 1 missing\n") {
		t.Fatalf("clone --all tally mismatch:\ngot:\n%s", stdout)
	}
	if _, err := os.Stat(base10); err != nil {
		t.Fatalf("clone --all must not auto-delete base10: %v", err)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "experiments", "10-Gone Note")); !os.IsNotExist(err) {
		t.Fatalf("clone --all must not re-clone missing entity 10")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "experiments", "12-Fresh Note", "report.md")); err != nil {
		t.Fatalf("clone --all must still clone untracked entity 12: %v", err)
	}
}

func TestCLICloneAllMissingDocInExistingDirAndNonRegularPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 33, "title": "Test"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/33":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           33,
				"title":        "Test",
				"body":         "hello\n",
				"content_type": 2,
				"uploads":      []any{},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/33/uploads":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")
	root := t.TempDir()
	env := cli.Env{
		WorkDir:    t.TempDir(),
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}

	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"clone", "--all", root}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("initial clone --all failed (code=%d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	reportPath := filepath.Join(root, "experiments", "33-Test", "report.md")
	if _, err := os.Stat(reportPath); err != nil {
		t.Fatalf("expected cloned report at %s: %v", reportPath, err)
	}
	if err := os.Remove(reportPath); err != nil {
		t.Fatal(err)
	}

	base33, err := state.Path(srv.URL, "experiments", "33")
	if err != nil {
		t.Fatal(err)
	}
	saved33, err := state.Load(srv.URL, "experiments", "33")
	if err != nil || saved33 == nil {
		t.Fatalf("expected saved state for 33: %v %v", saved33, err)
	}
	recordedPath, _ := saved33["path"].(string)
	wantLine := "! experiments/33  missing working copy at " + recordedPath + " (if moved, work there, or delete base to re-clone: " + base33 + ")\n"

	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", root}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("re-run clone --all failed (code=%d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), wantLine) {
		t.Fatalf("re-run clone --all missing diagnostic:\ngot:\n%s\nwant substring:\n%s", out.String(), wantLine)
	}
	if !strings.Contains(out.String(), "1 missing\n") {
		t.Fatalf("re-run clone --all tally mismatch:\ngot:\n%s", out.String())
	}

	if err := os.Mkdir(reportPath, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", root}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("clone --all with directory at recorded path failed (code=%d): stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), wantLine) || !strings.Contains(out.String(), "1 missing\n") {
		t.Fatalf("clone --all must treat directory at recorded path as missing:\ngot:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	re33 := filepath.Join(t.TempDir(), "re33.md")
	code = cli.RunWithEnv(context.Background(), []string{"clone", "33", "-o", re33}, nil, &out, &errBuf, env)
	wantSingle := "experiments/33 was tracked at " + recordedPath + " (no longer found on disk)"
	if code != cli.ExitError || !strings.Contains(errBuf.String(), wantSingle) {
		t.Fatalf("single clone must treat directory at recorded path as missing: code=%d stderr=%q", code, errBuf.String())
	}
}

func TestCLICloneAllRespectsConfiguredEntity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	var seenPaths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 10, "title": "Exp Ten"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items":
			if r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 10, "title": "Item Ten"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/10":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "title": "Exp Ten", "body": "exp\n", "content_type": 2, "uploads": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/items/10":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "title": "Item Ten", "body": "item\n", "content_type": 2, "uploads": []any{}})
		case r.Method == http.MethodGet && (r.URL.Path == "/api/v2/experiments/10/uploads" || r.URL.Path == "/api/v2/items/10/uploads"):
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("ELABFTW_BASE_URL", srv.URL)
	t.Setenv("ELABFTW_API_KEY", "1-test-key")

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".elport.toml"), []byte("entity = \"items\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingDir := filepath.Join(root, "existing")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingDir, "report.md"), []byte("---\nid: 10\nprofile: default\n---\n\nitem\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := cli.Env{
		WorkDir:    root,
		ClientOpts: []client.Option{client.WithRootCAs(srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs)},
	}
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), []string{"clone", "--all", root}, nil, &out, &errBuf, env)
	if code != cli.ExitOK {
		t.Fatalf("clone --all with configured entity=items failed (code=%d): stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(root, "experiments", "10-Exp Ten", "report.md")); err != nil {
		t.Fatalf("experiments/10 must be cloned when existing doc defaults to items: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "items", "10-Item Ten")); !os.IsNotExist(err) {
		t.Fatalf("items/10 must be treated as already present via configured entity=items")
	}

	badRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(badRoot, ".elport.toml"), []byte("entity = \"bogus\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeCalls := len(seenPaths)
	badEnv := cli.Env{
		WorkDir:    badRoot,
		ClientOpts: env.ClientOpts,
	}
	out.Reset()
	errBuf.Reset()
	code = cli.RunWithEnv(context.Background(), []string{"clone", "--all", badRoot}, nil, &out, &errBuf, badEnv)
	if code != cli.ExitError || !strings.Contains(errBuf.String(), "entity must be one of: experiments, items") {
		t.Fatalf("expected invalid configured entity error in clone --all, got code=%d stderr=%q", code, errBuf.String())
	}
	if len(seenPaths) != beforeCalls {
		t.Fatalf("invalid configured entity must not hit server: %v", seenPaths[beforeCalls:])
	}
}
