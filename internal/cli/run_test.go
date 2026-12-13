package cli_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/cli"
	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/state"
)

type memKeyring struct {
	items map[string]string
}

func (m *memKeyring) Get(service, user string) (string, error) {
	v, ok := m.items[service+":"+user]
	if !ok {
		return "", config.ErrNotFound
	}
	return v, nil
}

func (m *memKeyring) Set(service, user, password string) error {
	if m.items == nil {
		m.items = map[string]string{}
	}
	m.items[service+":"+user] = password
	return nil
}

func (m *memKeyring) Delete(service, user string) error {
	k := service + ":" + user
	if _, ok := m.items[k]; !ok {
		return config.ErrNotFound
	}
	delete(m.items, k)
	return nil
}

func TestRunLoginProfileWhoamiListActivityLogout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "12-secret-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v2/users/me":
			_, _ = w.Write([]byte(`{"userid":7,"fullname":"Ada Lovelace","email":"ada@example.test","team":3,"teams":[{"id":3,"name":"Lab","usergroup":2}],"is_sysadmin":false,"scope_experiments":2,"scope_items":1}`))
		case "/api/v2/info":
			_, _ = w.Write([]byte(`{"elabftw_version":"6.0.9"}`))
		case "/api/v2/apikeys":
			_, _ = w.Write([]byte(`[{"id":12,"can_write":1}]`))
		case "/api/v2/experiments":
			if r.URL.Query().Get("offset") != "0" {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":42,"date":"2026-11-23","title":"Assay 1","created_at":"2026-11-23 10:00:00","userid":7,"fullname":"Ada Lovelace"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	noColor := false
	kr := &memKeyring{}
	env := cli.Env{
		WorkDir:    t.TempDir(),
		Keyring:    kr,
		ClientOpts: []client.Option{client.WithRootCAs(pool)},
		IsTTY:      &noColor,
		TermWidth:  30,
		Now:        func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) },
	}

	var out, errBuf bytes.Buffer
	stdin := strings.NewReader(srv.URL + "\nwrong-key\n")
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, stdin, &out, &errBuf, env); code != cli.ExitError {
		t.Fatalf("login with a rejected api_key must fail: code=%d", code)
	}
	if !strings.Contains(errBuf.String(), srv.URL+"/ucp.php?tab=3") || !strings.Contains(errBuf.String(), "API 401") {
		t.Fatalf("login must point at the API key page and report the failed check: %q", errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "elport", "config.toml")); !os.IsNotExist(err) || len(kr.items) != 0 {
		t.Fatalf("failed login must not persist anything: %v %v", err, kr.items)
	}

	out.Reset()
	errBuf.Reset()
	stdin = strings.NewReader(srv.URL + "/\n12-secret-key\n")
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, stdin, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("login failed: code=%d stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), srv.URL+"/ucp.php?tab=3") || strings.Contains(out.String()+errBuf.String(), "12-secret-key") {
		t.Fatalf("unexpected login output: stdout=%q stderr=%q", out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"profile"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("profile failed: code=%d stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "* lab  "+srv.URL) {
		t.Errorf("unexpected profile output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"whoami"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("whoami failed: code=%d stderr=%q", code, errBuf.String())
	}
	for _, want := range []string{" - Ada Lovelace (uid 7)", "Profile   lab", "Team      Lab (#3) · admin", "API key   read-write", "Server    eLabFTW 6.0.9", "Scopes    experiments=team · items=self"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("whoami output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"list"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("list failed: code=%d stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "42  2026-11-23  Assay 1") {
		t.Errorf("unexpected list output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"activity"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("activity failed: code=%d stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Ada Lovelace  1 experiment · 1 active day") {
		t.Errorf("unexpected activity output:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"logout", "lab"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("logout failed: code=%d stderr=%q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "logged out profile lab") {
		t.Errorf("unexpected logout output: %q", out.String())
	}
}

func TestRunLoginRejectsEOFAndCanceledContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	kr := &memKeyring{}
	env := cli.Env{WorkDir: t.TempDir(), Keyring: kr}

	var out, errBuf bytes.Buffer
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, strings.NewReader("https://elab.example.test\n"), &out, &errBuf, env); code != cli.ExitError {
		t.Fatalf("login with missing api_key line should exit 1, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "api_key is required") {
		t.Errorf("unexpected stderr: %q", errBuf.String())
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(canceled, []string{"login", "lab"}, strings.NewReader("https://elab.example.test\nsecret\n"), &out, &errBuf, env); code != cli.ExitError {
		t.Fatalf("login with canceled ctx should exit 1, got %d", code)
	}
}

func TestRunViewCommentsStatusDiffAndFetchEndToEnd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")

	var postedComment string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/42":
			_, _ = w.Write([]byte(`{"id":42,"content_type":2,"body":"remote line\n","uploads":[{"id":9,"real_name":"a.csv","long_name":"x/a.csv","storage":1}],"steps":[{"ordering":1,"finished":1,"body":"Done step"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/42/uploads":
			_, _ = w.Write([]byte(`[{"id":9,"real_name":"a.csv","long_name":"x/a.csv","storage":1}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/42/uploads/9":
			_, _ = w.Write([]byte("col\n1\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/42/comments":
			_, _ = w.Write([]byte(`[{"fullname":"Ada","created_at":"2026-11-23","modified_at":"2026-11-23","comment":"Hi"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/experiments/42/comments":
			postedComment = "ok"
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/info":
			_, _ = w.Write([]byte(`{"elabftw_version":"6.0.9"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/users/me":
			_, _ = w.Write([]byte(`{"userid":7,"fullname":"Ada"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	kr := &memKeyring{}
	work := t.TempDir()
	env := cli.Env{
		WorkDir:    work,
		Keyring:    kr,
		ClientOpts: []client.Option{client.WithRootCAs(pool)},
	}

	var out, errBuf bytes.Buffer
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, strings.NewReader(srv.URL+"\n1-key\n"), &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("login: %d %s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	entityURL := srv.URL + "/experiments.php?mode=view&id=42"
	if code := cli.RunWithEnv(context.Background(), []string{"view", entityURL}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("view URL: %d %s", code, errBuf.String())
	}
	if out.String() != "remote line\n" || !strings.Contains(errBuf.String(), "step [x] Done step") {
		t.Fatalf("view output mismatch: stdout=%q stderr=%q", out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"comments", "42"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("comments 42: %d %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Ada 2026-11-23\nHi") {
		t.Fatalf("comments output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"comment", "42", "hello"}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("comment 42: %d %s", code, errBuf.String())
	}
	if postedComment != "ok" {
		t.Fatal("comment was not posted")
	}

	docDir := filepath.Join(work, "exp42")
	_ = os.MkdirAll(docDir, 0o755)
	docPath := filepath.Join(docDir, "report.md")
	_ = os.WriteFile(docPath, []byte("---\nid: 42\nentity: experiments\nprofile: lab\n---\n\nlocal line\n"), 0o644)

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"status", docPath}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("status: %d %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "mode: markdown") {
		t.Fatalf("status output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"diff", docPath}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("diff: %d %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "-remote line") || !strings.Contains(out.String(), "+local line") {
		t.Fatalf("diff output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"fetch", docDir}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("batch fetch: %d %s", code, errBuf.String())
	}
	if got, err := os.ReadFile(filepath.Join(docDir, "a.csv")); err != nil || string(got) != "col\n1\n" {
		t.Fatalf("batch fetch did not save a.csv: (%q, %v)", string(got), err)
	}

	_ = cli.RunWithEnv(context.Background(), []string{"logout", "lab"}, nil, &out, &errBuf, env)
	_ = os.WriteFile(filepath.Join(home, ".config", "elport", "config.toml"), []byte("default_profile = \"lab\"\n[profiles.lab]\nbase_url = \""+srv.URL+"\"\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(home, ".config", "elport", "state"), 0o700)
	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"status", docPath}, nil, &out, &errBuf, env); code != cli.ExitError {
		t.Fatalf("status without credentials should fail at remote step, got %d", code)
	}
	if !strings.Contains(out.String(), "uploads local:") {
		t.Errorf("status should print local section before failing on missing credentials: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}

func TestRunBatchPushSharesMeCacheAcrossDocuments(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")

	var meCalls, exp42Calls, exp43Calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/users/me":
			meCalls.Add(1)
			_, _ = w.Write([]byte(`{"userid":7,"team":3}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/42":
			exp42Calls.Add(1)
			_, _ = w.Write([]byte(`{"id":42,"title":"Doc 42","content_type":2,"body":"same 42\n","userid":7,"team":3,"canread_base":30,"uploads":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/43":
			exp43Calls.Add(1)
			_, _ = w.Write([]byte(`{"id":43,"title":"Doc 43","content_type":2,"body":"same 43\n","userid":7,"team":3,"canread_base":30,"uploads":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	kr := &memKeyring{}
	work := t.TempDir()
	env := cli.Env{
		WorkDir:    work,
		Keyring:    kr,
		ClientOpts: []client.Option{client.WithRootCAs(pool)},
	}

	var out, errBuf bytes.Buffer
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, strings.NewReader(srv.URL+"\n1-key\n"), &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("login failed: code=%d stderr=%q", code, errBuf.String())
	}
	if got := meCalls.Swap(0); got != 1 {
		t.Fatalf("login must verify the api_key with one /users/me call, got %d", got)
	}

	docs := []struct {
		dir  string
		id   string
		body string
	}{
		{"a", "42", "same 42\n"},
		{"b", "43", "same 43\n"},
	}
	writeDocs := func(extraMeta string) {
		for _, doc := range docs {
			sub := filepath.Join(work, doc.dir)
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "report.md"), []byte("---\nid: "+doc.id+"\nentity: experiments\nprofile: lab\ntitle: Doc "+doc.id+"\n"+extraMeta+"---\n\n"+doc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := state.Save(srv.URL, "experiments", doc.id, map[string]any{
				"remote_base": doc.body,
				"local_base":  doc.body,
				"meta_base":   map[string]any{"title": "Doc " + doc.id},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	batchPush := func() {
		t.Helper()
		exp42Calls.Store(0)
		exp43Calls.Store(0)
		meCalls.Store(0)
		out.Reset()
		errBuf.Reset()
		if code := cli.RunWithEnv(context.Background(), []string{"push", work}, nil, &out, &errBuf, env); code != cli.ExitOK {
			t.Fatalf("batch push failed: code=%d stdout=%q stderr=%q", code, out.String(), errBuf.String())
		}
		if exp42Calls.Load() != 1 || exp43Calls.Load() != 1 {
			t.Fatalf("expected both documents to be fetched once, got exp42=%d exp43=%d", exp42Calls.Load(), exp43Calls.Load())
		}
	}

	writeDocs("")
	batchPush()
	if got := meCalls.Load(); got != 0 {
		t.Fatalf("batch push of plain Markdown documents must not call /users/me, got %d", got)
	}

	writeDocs("read: team\n")
	batchPush()
	if got := meCalls.Load(); got != 1 {
		t.Fatalf("batch push across 2 documents needing identity on same profile must call /users/me once, got %d", got)
	}
}

func TestRunBatchStatusAndDiffRunConcurrentlyButPrintInInputOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")

	ids := []string{"41", "42", "43", "44", "45"}
	type barrier struct {
		seen chan struct{}
		once gosync.Once
	}
	var meCalls, infoCalls atomic.Int32
	var current atomic.Pointer[barrier]
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v2/users/me":
			meCalls.Add(1)
			_, _ = w.Write([]byte(`{"userid":7,"team":3}`))
		case r.URL.Path == "/api/v2/info":
			infoCalls.Add(1)
			time.Sleep(50 * time.Millisecond)
			_, _ = w.Write([]byte(`{"elabftw_version":"6.0.9"}`))
		case strings.HasPrefix(r.URL.Path, "/api/v2/experiments/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2/experiments/")
			if b := current.Load(); b != nil {
				switch id {
				case ids[0]:
					select {
					case <-b.seen:
					case <-time.After(5 * time.Second):
						http.Error(w, "first document was not fetched concurrently with the last", http.StatusInternalServerError)
						return
					}
				case ids[len(ids)-1]:
					b.once.Do(func() { close(b.seen) })
				}
			}
			_, _ = w.Write([]byte(`{"id":` + id + `,"title":"Doc ` + id + `","content_type":2,"body":"remote ` + id + ` <b>x</b>\n","userid":7,"team":3,"uploads":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	work := t.TempDir()
	env := cli.Env{WorkDir: work, Keyring: &memKeyring{}, ClientOpts: []client.Option{client.WithRootCAs(pool)}}
	var out, errBuf bytes.Buffer
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, strings.NewReader(srv.URL+"\n1-key\n"), &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("login failed: code=%d stderr=%q", code, errBuf.String())
	}
	var paths []string
	for i, id := range ids {
		sub := filepath.Join(work, string(rune('a'+i)))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(sub, "report.md")
		paths = append(paths, p)
		if err := os.WriteFile(p, []byte("---\nid: "+id+"\nentity: experiments\nprofile: lab\ntitle: Doc "+id+"\n---\n\nlocal "+id+" <b>x</b>\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		remote := "remote " + id + " <b>x</b>\n"
		if err := state.Save(srv.URL, "experiments", id, map[string]any{
			"remote_base": remote,
			"local_base":  remote,
			"meta_base":   map[string]any{"title": "Doc " + id},
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		command string
		warning string
		info    int32
	}{
		{"status", "eLabFTW 6.x strips raw HTML", 1},
		{"diff", "server normalization noise", 0},
	} {
		command := tc.command
		current.Store(&barrier{seen: make(chan struct{})})
		meCalls.Store(0)
		infoCalls.Store(0)
		out.Reset()
		errBuf.Reset()
		if code := cli.RunWithEnv(context.Background(), []string{command, work}, nil, &out, &errBuf, env); code != cli.ExitOK {
			t.Fatalf("%s failed: code=%d stdout=%q stderr=%q", command, code, out.String(), errBuf.String())
		}
		stdout := out.String()
		prev := -1
		for i, p := range paths {
			marker := p + "  "
			if command == "diff" {
				marker = "=== " + p + "\n"
			}
			at := strings.Index(stdout, marker)
			if at <= prev {
				t.Fatalf("%s output for %s is missing or out of input order:\n%s", command, p, stdout)
			}
			prev = at
			if command == "diff" {
				section := stdout[at+len(marker):]
				if i+1 < len(paths) {
					section = section[:strings.Index(section, "=== "+paths[i+1])]
				}
				for j, other := range ids {
					if strings.Contains(section, "local "+other) != (i == j) {
						t.Fatalf("diff section for %s is interleaved with document %s:\n%s", p, other, section)
					}
				}
			}
		}
		if got := strings.Count(errBuf.String(), tc.warning); got != len(ids) {
			t.Fatalf("%s: want one warning per document, got %d: %q", command, got, errBuf.String())
		}
		if got := infoCalls.Load(); got != tc.info {
			t.Fatalf("%s: concurrent documents must share /info, got %d calls, want %d", command, got, tc.info)
		}
		if got := meCalls.Load(); got > 1 {
			t.Fatalf("%s: concurrent documents must share /users/me, got %d", command, got)
		}
	}
}

func TestRunBatchPushDryRunRunsConcurrentlyWithoutWriting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")

	ids := []string{"41", "42", "43", "44", "45"}
	seen := make(chan struct{})
	var once gosync.Once
	var armed atomic.Bool
	var meCalls, infoCalls, catCalls, statCalls atomic.Int32
	var mu gosync.Mutex
	var writes []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if armed.Load() && r.Method != http.MethodGet {
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path)
			mu.Unlock()
		}
		switch {
		case r.URL.Path == "/api/v2/users/me":
			meCalls.Add(1)
			_, _ = w.Write([]byte(`{"userid":7,"team":3,"teams":[{"id":3,"is_admin":0}]}`))
		case r.URL.Path == "/api/v2/info":
			infoCalls.Add(1)
			time.Sleep(50 * time.Millisecond)
			_, _ = w.Write([]byte(`{"elabftw_version":"6.0.9"}`))
		case r.URL.Path == "/api/v2/teams/3/experiments_categories":
			catCalls.Add(1)
			_, _ = w.Write([]byte(`[{"id":5,"title":"Assay"}]`))
		case r.URL.Path == "/api/v2/teams/3/experiments_status":
			statCalls.Add(1)
			_, _ = w.Write([]byte(`[{"id":6,"title":"Running"}]`))
		case strings.HasPrefix(r.URL.Path, "/api/v2/experiments/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2/experiments/")
			if armed.Load() {
				switch id {
				case ids[0]:
					select {
					case <-seen:
					case <-time.After(5 * time.Second):
						http.Error(w, "first document was not fetched concurrently with the last", http.StatusInternalServerError)
						return
					}
				case ids[len(ids)-1]:
					once.Do(func() { close(seen) })
				}
			}
			_, _ = w.Write([]byte(`{"id":` + id + `,"title":"Doc ` + id + `","content_type":2,"body":"remote ` + id + `\n","userid":7,"team":3,"canread_base":20,"uploads":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	work := t.TempDir()
	env := cli.Env{WorkDir: work, Keyring: &memKeyring{}, ClientOpts: []client.Option{client.WithRootCAs(pool)}}
	var out, errBuf bytes.Buffer
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, strings.NewReader(srv.URL+"\n1-key\n"), &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("login failed: code=%d stderr=%q", code, errBuf.String())
	}
	var paths []string
	contents := map[string]string{}
	bases := map[string]map[string]any{}
	for i, id := range ids {
		sub := filepath.Join(work, string(rune('a'+i)))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(sub, "report.md")
		paths = append(paths, p)
		content := "---\nid: " + id + "\nentity: experiments\nprofile: lab\ntitle: Doc " + id + "\ncategory: Assay\nstatus: Running\nread: team\n---\n\nlocal " + id + " <b>x</b>\n"
		contents[p] = content
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		remote := "remote " + id + "\n"
		if err := state.Save(srv.URL, "experiments", id, map[string]any{
			"remote_base": remote,
			"local_base":  remote,
			"meta_base":   map[string]any{"title": "Doc " + id},
		}); err != nil {
			t.Fatal(err)
		}
		saved, err := state.Load(srv.URL, "experiments", id)
		if err != nil {
			t.Fatal(err)
		}
		bases[id] = saved
	}

	armed.Store(true)
	meCalls.Store(0)
	out.Reset()
	errBuf.Reset()
	if code := cli.RunWithEnv(context.Background(), []string{"push", "--dry-run", work}, nil, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("push --dry-run failed: code=%d stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	stdout := out.String()
	prev := -1
	for i, p := range paths {
		for _, marker := range []string{"✓ " + p + "  experiments/" + ids[i] + "  dry run\n", "=== " + p + "\n"} {
			at := strings.Index(stdout, marker)
			if at <= prev {
				t.Fatalf("dry-run output %q is missing or out of input order:\n%s", marker, stdout)
			}
			prev = at
		}
		section := stdout[prev:]
		if i+1 < len(paths) {
			section = section[:strings.Index(section, "✓ "+paths[i+1])]
		}
		for _, want := range []string{"category: 5", "status: Running", "permissions: read→team"} {
			if !strings.Contains(section, want) {
				t.Fatalf("dry-run plan for %s is missing %q:\n%s", p, want, section)
			}
		}
	}
	if got := strings.Count(errBuf.String(), "eLabFTW 6.x strips raw HTML"); got != len(ids) {
		t.Fatalf("want one raw-HTML warning per document, got %d: %q", got, errBuf.String())
	}
	if meCalls.Load() != 1 || infoCalls.Load() != 1 || catCalls.Load() != 1 || statCalls.Load() != 1 {
		t.Fatalf("concurrent documents must share cached lookups: me=%d info=%d categories=%d statuses=%d", meCalls.Load(), infoCalls.Load(), catCalls.Load(), statCalls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 0 {
		t.Fatalf("push --dry-run must only send GET requests, got %v", writes)
	}
	for i, p := range paths {
		if got, err := os.ReadFile(p); err != nil || string(got) != contents[p] {
			t.Fatalf("push --dry-run changed %s: %q err=%v", p, got, err)
		}
		saved, err := state.Load(srv.URL, "experiments", ids[i])
		if err != nil || fmt.Sprint(saved) != fmt.Sprint(bases[ids[i]]) {
			t.Fatalf("push --dry-run changed the base of %s: %v err=%v", ids[i], saved, err)
		}
	}
}

func TestRunBatchIdentityComesFromProcessedDocument(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v2/users/me":
			_, _ = w.Write([]byte(`{"userid":7,"team":3}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/experiments":
			w.Header().Set("Location", "/api/v2/experiments/77")
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/experiments/77":
			_, _ = w.Write([]byte(`{"id":77,"title":"New","content_type":2,"body":"","userid":7,"team":3}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/experiments/77":
			http.Error(w, `{"description":"rejected"}`, http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	work := t.TempDir()
	env := cli.Env{WorkDir: work, Keyring: &memKeyring{}, ClientOpts: []client.Option{client.WithRootCAs(pool)}}
	var out, errBuf bytes.Buffer
	if code := cli.RunWithEnv(context.Background(), []string{"login", "lab"}, strings.NewReader(srv.URL+"\n1-key\n"), &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("login failed: code=%d stderr=%q", code, errBuf.String())
	}
	write := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int, args ...string) string {
		t.Helper()
		out.Reset()
		errBuf.Reset()
		if code := cli.RunWithEnv(context.Background(), args, nil, &out, &errBuf, env); code != want {
			t.Fatalf("%v: code=%d, want %d; stdout=%q stderr=%q", args, code, want, out.String(), errBuf.String())
		}
		return out.String()
	}
	expectLine := func(stdout, prefix string) {
		t.Helper()
		if !strings.Contains(stdout, prefix) {
			t.Fatalf("batch output missing %q:\n%s\nstderr:\n%s", prefix, stdout, errBuf.String())
		}
	}

	pushDir := filepath.Join(work, "push")
	newDoc := filepath.Join(pushDir, "a", "new.md")
	write(newDoc, "---\ntitle: New\nprofile: lab\n---\n\nhello\n")
	badID := filepath.Join(pushDir, "b", "bad.md")
	write(badID, "---\nid: 0\nprofile: lab\n---\n\nbad id\n")
	stdout := run(cli.ExitError, "push", newDoc, badID)
	expectLine(stdout, "✗ "+newDoc+"  experiments/77  ")
	expectLine(stdout, "✗ "+badID+"  experiments/-  ")
	if got, _ := os.ReadFile(newDoc); !strings.Contains(string(got), "id: 77") {
		t.Fatalf("created id must be persisted before the failing step: %q", got)
	}

	statusDir := filepath.Join(work, "status")
	plain := filepath.Join(statusDir, "plain", "doc.md")
	configured := filepath.Join(statusDir, "configured", "doc.md")
	pinned := filepath.Join(statusDir, "pinned", "doc.md")
	write(plain, "---\ntitle: Plain\n---\n\nbody\n")
	write(configured, "---\ntitle: Configured\n---\n\nbody\n")
	write(filepath.Join(statusDir, "configured", ".elport.toml"), "entity = \"items\"\n")
	write(pinned, "---\nentity: experiments\ntitle: Pinned\n---\n\nbody\n")

	stdout = run(cli.ExitOK, "status", plain, configured, pinned)
	expectLine(stdout, "* "+plain+"  experiments/-  not pushed yet\n")
	expectLine(stdout, "* "+configured+"  items/-  not pushed yet\n")
	expectLine(stdout, "* "+pinned+"  experiments/-  not pushed yet\n")

	stdout = run(cli.ExitError, "status", "--entity", "items", plain, configured, pinned)
	expectLine(stdout, "* "+plain+"  items/-  not pushed yet\n")
	expectLine(stdout, "* "+configured+"  items/-  not pushed yet\n")
	expectLine(stdout, "✗ "+pinned+"  experiments/-  entity mismatch between frontmatter and CLI\n")
}
