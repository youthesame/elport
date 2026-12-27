package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/cli"
	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/sync"
)

type liveTarget struct {
	url      string
	ownerKey string
	peerKey  string
}

type liveUser struct {
	target liveTarget
	key    string
	home   string
}

type liveResult struct {
	code   int
	stdout string
	stderr string
}

func (r liveResult) String() string {
	return fmt.Sprintf("code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
}

func liveContractTarget(t *testing.T) liveTarget {
	t.Helper()
	raw := os.Getenv("ELPORT_CONTRACT_URL")
	if raw == "" {
		t.Skip("set ELPORT_CONTRACT_URL via testdata/contract/elab-container.sh run ...")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() != "127.0.0.1" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		t.Fatalf("ELPORT_CONTRACT_URL must be https://127.0.0.1:<port>, got %q", raw)
	}
	if port, err := strconv.Atoi(u.Port()); err != nil || port <= 0 || port > 65535 {
		t.Fatalf("ELPORT_CONTRACT_URL must be https://127.0.0.1:<port>, got %q", raw)
	}
	target := liveTarget{
		url:      "https://127.0.0.1:" + u.Port(),
		ownerKey: os.Getenv("ELPORT_CONTRACT_OWNER_KEY"),
		peerKey:  os.Getenv("ELPORT_CONTRACT_PEER_KEY"),
	}
	if target.ownerKey == "" || target.peerKey == "" {
		t.Fatal("ELPORT_CONTRACT_OWNER_KEY and ELPORT_CONTRACT_PEER_KEY must be set with ELPORT_CONTRACT_URL")
	}
	return target
}

func (lt liveTarget) user(t *testing.T, key string) liveUser {
	return liveUser{target: lt, key: key, home: t.TempDir()}
}

func (u liveUser) run(t *testing.T, workDir string, args ...string) liveResult {
	t.Helper()
	t.Setenv("HOME", u.home)
	t.Setenv("USERPROFILE", u.home)
	t.Setenv("ELABFTW_BASE_URL", u.target.url)
	t.Setenv("ELABFTW_API_KEY", u.key)
	t.Setenv("ELPORT_READ_ONLY", "")
	t.Setenv("NO_COLOR", "1")
	tty := false
	env := cli.Env{WorkDir: workDir, Keyring: &memKeyring{}, IsTTY: &tty}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(ctx, args, strings.NewReader(""), &out, &errBuf, env)
	return liveResult{code: code, stdout: out.String(), stderr: errBuf.String()}
}

func (u liveUser) mustRun(t *testing.T, workDir string, args ...string) liveResult {
	t.Helper()
	res := u.run(t, workDir, args...)
	if res.code != cli.ExitOK {
		t.Fatalf("elport %s failed: %s", strings.Join(args, " "), res)
	}
	return res
}

func (u liveUser) mustFail(t *testing.T, workDir, want string, args ...string) liveResult {
	t.Helper()
	res := u.run(t, workDir, args...)
	if res.code != cli.ExitError || !strings.Contains(res.stderr+res.stdout, want) {
		t.Fatalf("elport %s: want exit %d mentioning %q, got %s", strings.Join(args, " "), cli.ExitError, want, res)
	}
	return res
}

func (u liveUser) api(t *testing.T) *client.Client {
	t.Helper()
	c, err := client.New(u.target.url, config.NewAPIKey(u.key), true)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	return c
}

func (u liveUser) raw(t *testing.T, method, path, body string) (int, http.Header, []byte) {
	t.Helper()
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if certFile := os.Getenv("SSL_CERT_FILE"); certFile != "" {
		pemBytes, err := os.ReadFile(certFile)
		if err != nil || !pool.AppendCertsFromPEM(pemBytes) {
			t.Fatalf("read SSL_CERT_FILE %s: %v", certFile, err)
		}
	}
	hc := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer hc.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.target.url+"/api/v2"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", u.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, data
}

func (u liveUser) getEntity(t *testing.T, entity string, eid int) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := u.api(t).GetRaw(ctx, entity, eid)
	if err != nil {
		t.Fatalf("GET %s/%d: %v", entity, eid, err)
	}
	return got
}

func (u liveUser) patchEntity(t *testing.T, entity string, eid int, payload map[string]any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := u.api(t).Patch(ctx, entity, eid, payload)
	if err != nil {
		t.Fatalf("PATCH %s/%d %v: %v", entity, eid, payload, err)
	}
	return got
}

func (u liveUser) get(t *testing.T, eid int) map[string]any {
	t.Helper()
	return u.getEntity(t, "experiments", eid)
}

func (u liveUser) patch(t *testing.T, eid int, payload map[string]any) map[string]any {
	t.Helper()
	return u.patchEntity(t, "experiments", eid, payload)
}

func (u liveUser) uploads(t *testing.T, eid int) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := u.api(t).Uploads(ctx, "experiments", eid)
	if err != nil {
		t.Fatalf("GET experiments/%d/uploads: %v", eid, err)
	}
	return got
}

func field(m map[string]any, key string) string {
	if v, ok := m[key]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readDoc(t *testing.T, path string) (frontmatter.Meta, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	meta, body, err := frontmatter.Parse(string(raw))
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return meta, body
}

func docID(t *testing.T, path string) int {
	t.Helper()
	meta, _ := readDoc(t, path)
	eid, err := frontmatter.ParseServerID(meta.Values["id"])
	if err != nil {
		t.Fatalf("%s has no server id: %v", path, err)
	}
	return eid
}

func replaceBody(t *testing.T, path, body string) {
	t.Helper()
	meta, _ := readDoc(t, path)
	writeFile(t, path, []byte(frontmatter.Render(meta, body)))
}

func setMeta(t *testing.T, path, key string, value any) {
	t.Helper()
	meta, body := readDoc(t, path)
	meta.Set(key, value)
	writeFile(t, path, []byte(frontmatter.Render(meta, body)))
}

func pngBytes(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := range 4 {
		for y := range 4 {
			img.Set(x, y, color.RGBA{R: shade, G: 64, B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestLiveContract(t *testing.T) {
	target := liveContractTarget(t)
	seedOwner := target.user(t, target.ownerKey)
	if res := seedOwner.mustRun(t, t.TempDir(), "whoami"); !strings.Contains(res.stdout, "Owner Contract") || !strings.Contains(res.stdout, "Contract Lab") {
		t.Fatalf("whoami over verified TLS did not reach the seeded owner: %s", res)
	}

	t.Run("upstream POST defaults and owner PATCH on a locked entity", func(t *testing.T) {
		owner := target.user(t, target.ownerKey)
		status, hdr, _ := owner.raw(t, http.MethodPost, "/experiments", "{}")
		if status != http.StatusCreated {
			t.Fatalf("POST /experiments = %d, want 201", status)
		}
		loc := strings.TrimRight(hdr.Get("Location"), "/")
		eid, err := strconv.Atoi(loc[strings.LastIndexByte(loc, '/')+1:])
		if err != nil {
			t.Fatalf("Location %q carries no id: %v", loc, err)
		}
		fresh := owner.get(t, eid)
		if fresh["body"] != nil || field(fresh, "content_type") != "1" || field(fresh, "locked") != "0" {
			t.Fatalf("fresh POST entity: body=%#v content_type=%v locked=%v, want nil/1/0", fresh["body"], fresh["content_type"], fresh["locked"])
		}
		owner.patch(t, eid, map[string]any{"action": "lock"})
		if got := owner.get(t, eid); field(got, "locked") != "1" {
			t.Fatalf("locked after lock action = %v, want 1", got["locked"])
		}
		after := owner.patch(t, eid, map[string]any{"body": "<p>after lock</p>", "content_type": 1})
		if field(after, "body") != "<p>after lock</p>" {
			t.Fatalf("owner PATCH on locked entity returned body %q", field(after, "body"))
		}
		if got := owner.get(t, eid); field(got, "locked") != "1" || field(got, "body") != "<p>after lock</p>" {
			t.Fatalf("server must accept owner writes on a locked entity (client-side refusal is mandatory): %v", got)
		}
	})

	t.Run("push refuses a locked entity even with --force", func(t *testing.T) {
		owner := target.user(t, target.ownerKey)
		work := t.TempDir()
		doc := filepath.Join(work, "report.md")
		writeFile(t, doc, []byte("---\ntitle: Locked contract\n---\n# Locked\n\nfirst\n"))
		owner.mustRun(t, work, "push", doc)
		eid := docID(t, doc)
		before := field(owner.get(t, eid), "body")
		owner.patch(t, eid, map[string]any{"action": "lock"})
		replaceBody(t, doc, "# Locked\n\nsecond\n")

		res := owner.mustRun(t, work, "status", doc)
		if !strings.Contains(res.stdout, "lock: locked") {
			t.Fatalf("status should report the lock: %s", res)
		}
		owner.mustFail(t, work, "is locked", "push", doc)
		owner.mustFail(t, work, "is locked", "push", "--force", doc)
		if got := owner.get(t, eid); field(got, "body") != before || field(got, "locked") != "1" {
			t.Fatalf("refused push mutated the locked entity: %v", got)
		}
		if _, body := readDoc(t, doc); body != "# Locked\n\nsecond\n" {
			t.Fatalf("refused push mutated the local body: %q", body)
		}
	})

	t.Run("team catalog discovery and resolution", func(t *testing.T) {
		owner := target.user(t, target.ownerKey)
		work := t.TempDir()
		doc := filepath.Join(work, "report.md")
		writeFile(t, doc, []byte("---\ntitle: Catalog contract\n---\n# Catalog\n\nbody\n"))
		owner.mustRun(t, work, "push", doc)
		eid := docID(t, doc)
		before := owner.get(t, eid)

		setMeta(t, doc, "category", "No Such Category")
		owner.mustFail(t, work, "category not found: No Such Category (available: Synthesis, Analysis)", "push", "-n", doc)
		owner.mustFail(t, work, "(available: Synthesis, Analysis)", "push", doc)
		setMeta(t, doc, "category", "Synthesis")
		setMeta(t, doc, "status", "No Such Status")
		res := owner.mustFail(t, work, "status not found: No Such Status (available: ", "push", "-n", doc)
		if !strings.Contains(res.stderr, "Running") || !strings.Contains(res.stderr, "Completed") {
			t.Fatalf("status listing misses seeded statuses: %s", res)
		}
		mid := owner.get(t, eid)
		for _, key := range []string{"body", "category", "status", "modified_at"} {
			if field(mid, key) != field(before, key) {
				t.Fatalf("unresolved catalog push mutated remote %s: %q -> %q", key, field(before, key), field(mid, key))
			}
		}

		setMeta(t, doc, "status", "Running")
		owner.mustRun(t, work, "push", "-n", doc)
		owner.mustRun(t, work, "push", doc)
		got := owner.get(t, eid)
		if field(got, "category_title") != "Synthesis" || field(got, "status_title") != "Running" {
			t.Fatalf("category/status not persisted: category_title=%q status_title=%q", field(got, "category_title"), field(got, "status_title"))
		}
		res = owner.mustRun(t, work, "status", work)
		if !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
			t.Fatalf("status after catalog push should be up to date: %s", res)
		}
		owner.mustRun(t, work, "pull", doc)
		meta, _ := readDoc(t, doc)
		if fmt.Sprint(meta.Values["category"]) != "Synthesis" || fmt.Sprint(meta.Values["status"]) != "Running" {
			t.Fatalf("pull rewrote catalog front matter: category=%v status=%v", meta.Values["category"], meta.Values["status"])
		}
	})

	t.Run("markdown sync reuses attachments by SHA-256 and round-trips through clone and pull", func(t *testing.T) {
		owner := target.user(t, target.ownerKey)
		work := t.TempDir()
		doc := filepath.Join(work, "report.md")
		fig := pngBytes(t, 200)
		writeFile(t, filepath.Join(work, "fig.png"), fig)
		body := "# Markdown contract\n\nSee the figure.\n\n![fig](fig.png)\n"
		writeFile(t, doc, []byte("---\ntitle: Markdown contract\nformat: markdown\n---\n"+body))

		owner.mustRun(t, work, "push", doc)
		eid := docID(t, doc)
		if _, local := readDoc(t, doc); local != body {
			t.Fatalf("push mutated the local body: %q", local)
		}
		ups := owner.uploads(t, eid)
		if len(ups) != 1 || field(ups[0], "hash") != sha256Hex(fig) {
			t.Fatalf("first push uploads = %v, want one upload with sha256 %s", ups, sha256Hex(fig))
		}
		remote := owner.get(t, eid)
		if field(remote, "content_type") != "2" || strings.Contains(field(remote, "body"), "](fig.png)") {
			t.Fatalf("remote markdown body should reference the attachment URL: %v", remote["body"])
		}

		second := target.user(t, target.ownerKey)
		cloneDir := t.TempDir()
		cloned := filepath.Join(cloneDir, "report.md")
		second.mustRun(t, cloneDir, "clone", strconv.Itoa(eid), "-o", cloned)
		if _, clonedBody := readDoc(t, cloned); clonedBody != body {
			t.Fatalf("clone did not reverse attachment URLs to local paths: %q", clonedBody)
		}
		if gotFig, err := os.ReadFile(filepath.Join(cloneDir, "fig.png")); err != nil || !bytes.Equal(gotFig, fig) {
			t.Fatalf("clone did not download fig.png byte-for-byte: %v", err)
		}

		owner.mustRun(t, work, "push", doc)
		body2 := body + "\nThe same figure again:\n\n![same bytes](fig.png)\n"
		replaceBody(t, doc, body2)
		owner.mustRun(t, work, "push", doc)
		if ups := owner.uploads(t, eid); len(ups) != 1 {
			t.Fatalf("identical bytes were uploaded again: %d uploads", len(ups))
		}

		fig2 := pngBytes(t, 50)
		writeFile(t, filepath.Join(work, "fig.png"), fig2)
		body3 := body2 + "\nUpdated figure bytes.\n"
		replaceBody(t, doc, body3)
		owner.mustRun(t, work, "push", doc)
		ups = owner.uploads(t, eid)
		if len(ups) != 2 {
			t.Fatalf("changed bytes at same filename should upload new attachment without deleting old: got %d uploads", len(ups))
		}
		hashes := map[string]bool{field(ups[0], "hash"): true, field(ups[1], "hash"): true}
		if !hashes[sha256Hex(fig)] || !hashes[sha256Hex(fig2)] {
			t.Fatalf("expected both attachment sha256 digests on server, got %v", ups)
		}
		res := owner.mustRun(t, work, "status", work)
		if !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
			t.Fatalf("status after push should be up to date: %s", res)
		}
		if res := owner.mustRun(t, work, "diff", doc); res.stdout != "" {
			t.Fatalf("diff after push should be empty: %s", res)
		}

		second.mustRun(t, cloneDir, "pull", cloned)
		wantPulled := strings.ReplaceAll(body3, "(fig.png)", "(fig-2.png)")
		if _, pulledBody := readDoc(t, cloned); pulledBody != wantPulled {
			t.Fatalf("pull did not apply remote markdown update:\ngot:  %q\nwant: %q", pulledBody, wantPulled)
		}
		if gotOrig, err := os.ReadFile(filepath.Join(cloneDir, "fig.png")); err != nil || !bytes.Equal(gotOrig, fig) {
			t.Fatalf("pull overwrote original fig.png: %v", err)
		}
		if gotNew, err := os.ReadFile(filepath.Join(cloneDir, "fig-2.png")); err != nil || !bytes.Equal(gotNew, fig2) {
			t.Fatalf("pull did not write disambiguated fig-2.png byte-for-byte: %v", err)
		}
		res = second.mustRun(t, cloneDir, "status", cloneDir)
		if !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
			t.Fatalf("status after pull should be up to date: %s", res)
		}
		if res := second.mustRun(t, cloneDir, "diff", cloned); res.stdout != "" {
			t.Fatalf("diff after pull should be empty: %s", res)
		}
		second.mustRun(t, cloneDir, "push", cloned)
		if ups := owner.uploads(t, eid); len(ups) != 2 {
			t.Fatalf("push from the clone duplicated attachments: %d uploads", len(ups))
		}

		clonedMeta, _ := readDoc(t, cloned)
		if clonedMeta.Has("format") {
			t.Fatalf("cloned markdown doc must omit format: to follow server, got %#v", clonedMeta.Values)
		}
		owner.patch(t, eid, map[string]any{"body": ""})
		second.mustFail(t, cloneDir, "remote changed", "push", cloned)
		if got := owner.get(t, eid); field(got, "content_type") != "2" {
			t.Fatalf("cleared existing markdown entity must stay content_type=2, got %v", got["content_type"])
		}
		second.mustRun(t, cloneDir, "push", "--force", cloned)
		if got := owner.get(t, eid); field(got, "content_type") != "2" {
			t.Fatalf("force push on existing markdown entity with omitted format must stay content_type=2, got %v", got["content_type"])
		}
	})

	t.Run("default html bidirectional sync survives Filter::body TinyMCE noise merge and security", func(t *testing.T) {
		owner := target.user(t, target.ownerKey)
		work := t.TempDir()
		doc := filepath.Join(work, "report.md")
		figData := pngBytes(t, 90)
		writeFile(t, filepath.Join(work, "fig.png"), figData)
		owner.mustRun(t, work, "new", "-o", doc, "HTML contract")
		eid := docID(t, doc)
		initMeta, _ := readDoc(t, doc)
		if initMeta.Has("format") {
			t.Fatalf("default elport new must not write format: into frontmatter, got %#v", initMeta.Values)
		}
		if got := owner.get(t, eid); field(got, "content_type") != "1" {
			t.Fatalf("default elport new content_type = %v, want 1", got["content_type"])
		}

		body := "# HTML contract\n\n" +
			"<!-- keep local note -->\n" +
			"<figure><img src=\"fig.png\" width=\"60%\"><figcaption>Figure 1: H<sub>2</sub>O</figcaption></figure>\n\n" +
			"Yield x<sup>2</sup> with <s>old</s> value and inline $\\eta = 1 - e^{-kt}$ math, price \\$100.\n\n" +
			"| a | b |\n|---|---|\n| 1<br>2 | 3 |\n\n" +
			"```python\nx = \"$5\"\nif x < 1:\n    print(x)\n```\n\n" +
			"Tail paragraph.\n"
		replaceBody(t, doc, body)

		owner.mustRun(t, work, "push", doc)
		remote := owner.get(t, eid)
		stored := field(remote, "body")
		if field(remote, "content_type") != "1" {
			t.Fatalf("html publish content_type = %v, want 1", remote["content_type"])
		}
		for _, want := range []string{"<figure>", "width=\"60%\"", "<figcaption>", "<sub>2</sub>", "<sup>2</sup>", "<s>old</s>",
			"$\\eta = 1 - e^{-kt}$", "<br", "language-python", "app/download.php"} {
			if !strings.Contains(stored, want) {
				t.Fatalf("stored HTML lost %q:\n%s", want, stored)
			}
		}
		if ups := owner.uploads(t, eid); len(ups) != 1 {
			t.Fatalf("html publish uploads = %d, want 1", len(ups))
		}
		if _, local := readDoc(t, doc); local != body {
			t.Fatalf("html push mutated the local body: %q", local)
		}
		res := owner.mustRun(t, work, "status", work)
		if !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
			t.Fatalf("status right after html publish should be up to date: %s", res)
		}
		if res := owner.mustRun(t, work, "diff", doc); res.stdout != "" {
			t.Fatalf("Filter::body() introduced a spurious diff: %s", res)
		}
		owner.mustRun(t, work, "push", doc)
		if got := field(owner.get(t, eid), "body"); got != stored {
			t.Fatalf("re-push of an unchanged html document changed the body:\n%s\n%s", stored, got)
		}

		ups := owner.uploads(t, eid)
		tinyRel := fmt.Sprintf("app/download.php?name=%s&f=%s&storage=%s",
			url.QueryEscape(field(ups[0], "real_name")),
			url.QueryEscape(field(ups[0], "long_name")),
			field(ups[0], "storage"))
		absPrefix := target.url + "/app/download.php?"
		tinyBody := stored
		if idx := strings.Index(tinyBody, absPrefix); idx >= 0 {
			end := strings.IndexByte(tinyBody[idx:], '"')
			if end > 0 {
				tinyBody = tinyBody[:idx] + tinyRel + tinyBody[idx+end:]
			}
		}
		owner.patch(t, eid, map[string]any{"body": tinyBody})
		res = owner.mustRun(t, work, "status", doc)
		if !strings.Contains(res.stdout, "remote: unchanged") {
			t.Fatalf("TinyMCE relative URL rewrite should be treated as unchanged: %s", res)
		}

		peer := target.user(t, target.peerKey)
		peerDir := t.TempDir()
		peerDoc := filepath.Join(peerDir, "report.md")
		peer.mustRun(t, peerDir, "clone", strconv.Itoa(eid), "-o", peerDoc)
		if _, peerBody := readDoc(t, peerDoc); !strings.Contains(peerBody, "HTML contract") || !strings.Contains(peerBody, "fig.png") {
			t.Fatalf("peer clone of HTML entity failed: %q", peerBody)
		}
		if gotFig, err := os.ReadFile(filepath.Join(peerDir, "fig.png")); err != nil || !bytes.Equal(gotFig, figData) {
			t.Fatalf("peer clone did not download fig.png byte-for-byte: %v", err)
		}

		webEdit := field(owner.get(t, eid), "body") + "<p>edited in the Web UI</p>"
		owner.patch(t, eid, map[string]any{"body": webEdit})
		edited := field(owner.get(t, eid), "body")
		res = owner.mustRun(t, work, "status", doc)
		if !strings.Contains(res.stdout, "remote: changed") {
			t.Fatalf("status should notice the Web UI edit: %s", res)
		}
		owner.mustFail(t, work, "remote changed", "push", "-n", doc)
		if got := field(owner.get(t, eid), "body"); got != edited {
			t.Fatalf("refused html push mutated the remote body")
		}
		owner.mustRun(t, work, "pull", doc)
		_, pulledBody := readDoc(t, doc)
		if !strings.Contains(pulledBody, "edited in the Web UI") || !strings.Contains(pulledBody, "<!-- keep local note -->") {
			t.Fatalf("pull did not bring back Web UI HTML edit while preserving local comment:\n%s", pulledBody)
		}
		res = owner.mustRun(t, work, "status", work)
		if !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
			t.Fatalf("status after html pull should be up to date: %s", res)
		}
		if res := owner.mustRun(t, work, "diff", doc); res.stdout != "" {
			t.Fatalf("diff after html pull should be empty: %s", res)
		}

		curRemote := field(owner.get(t, eid), "body")
		owner.patch(t, eid, map[string]any{"body": strings.Replace(curRemote, "edited in the Web UI", "edited again in Web UI", 1)})
		replaceBody(t, doc, strings.Replace(pulledBody, "# HTML contract", "# HTML contract merged", 1))
		owner.mustFail(t, work, "remote changed", "push", doc)
		owner.mustRun(t, work, "merge", doc)
		owner.mustRun(t, work, "push", doc)
		mergedRemote := field(owner.get(t, eid), "body")
		if !strings.Contains(mergedRemote, "HTML contract merged") || !strings.Contains(mergedRemote, "edited again in Web UI") {
			t.Fatalf("merged HTML push missing edits:\n%s", mergedRemote)
		}

		secWork := t.TempDir()
		secDoc := filepath.Join(secWork, "report.md")
		writeFile(t, filepath.Join(secWork, "secret.csv"), []byte("topsecret,1\n"))
		status, hdr, _ := owner.raw(t, http.MethodPost, "/experiments", `{"title":"Remote HTML secret","content_type":1}`)
		if status != http.StatusCreated {
			t.Fatalf("POST secret experiment = %d", status)
		}
		loc := strings.TrimRight(hdr.Get("Location"), "/")
		secID, err := strconv.Atoi(loc[strings.LastIndexByte(loc, '/')+1:])
		if err != nil {
			t.Fatal(err)
		}
		owner.patch(t, secID, map[string]any{
			"content_type": 1,
			"body":         `<figure><figcaption>[x](secret.csv)</figcaption></figure><p style="color:red;">![x](secret.csv)</p><p><a href="secret.csv">s</a></p>`,
		})
		owner.mustRun(t, secWork, "clone", strconv.Itoa(secID), "-o", secDoc)
		owner.mustRun(t, secWork, "push", "--force", secDoc)
		if ups := owner.uploads(t, secID); len(ups) != 0 {
			t.Fatalf("remote HTML paths must NEVER authorize uploading local secret.csv, got %d upload(s): %v", len(ups), ups)
		}
	})

	t.Run("opt-in front matter date sync on experiments and items", func(t *testing.T) {
		for _, entity := range []string{"experiments", "items"} {
			t.Run(entity, func(t *testing.T) {
				owner := target.user(t, target.ownerKey)
				work := t.TempDir()
				doc := filepath.Join(work, "report.md")
				writeFile(t, doc, []byte(fmt.Sprintf("---\nentity: %s\ntitle: Date contract %s\ndate: 2026-08-15\n---\n# Date\n\nbody\n", entity, entity)))

				dry := owner.mustRun(t, work, "push", "-n", doc)
				if !strings.Contains(dry.stdout, "date: 2026-08-15\n") {
					t.Fatalf("push -n missing date line: %s", dry)
				}
				pushed := owner.mustRun(t, work, "push", doc)
				if !strings.Contains(pushed.stdout, "  date: 2026-08-15\n") {
					t.Fatalf("push stdout missing date line: %s", pushed)
				}
				eid := docID(t, doc)
				if got := field(owner.getEntity(t, entity, eid), "date"); got != "2026-08-15" {
					t.Fatalf("remote %s/%d date = %q, want 2026-08-15", entity, eid, got)
				}
				if res := owner.mustRun(t, work, "status", work); !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
					t.Fatalf("status after date push should be up to date: %s", res)
				}

				second := target.user(t, target.ownerKey)
				cloneDir := t.TempDir()
				cloned := filepath.Join(cloneDir, "report.md")
				second.mustRun(t, cloneDir, "clone", "--entity", entity, strconv.Itoa(eid), "-o", cloned)
				clonedMeta, _ := readDoc(t, cloned)
				if clonedMeta.Has("date") {
					t.Fatalf("clone must omit date: by default, got %#v", clonedMeta.Values)
				}

				owner.patchEntity(t, entity, eid, map[string]any{"date": "2026-09-01"})

				second.mustRun(t, cloneDir, "pull", cloned)
				clonedMeta, _ = readDoc(t, cloned)
				if clonedMeta.Has("date") {
					t.Fatalf("pull on non-opted-in document must not inject date:, got %#v", clonedMeta.Values)
				}

				owner.mustRun(t, work, "pull", doc)
				meta, body := readDoc(t, doc)
				if fmt.Sprint(meta.Values["date"]) != "2026-09-01" {
					t.Fatalf("pull on opted-in document did not update date: got %#v, want 2026-09-01", meta.Values["date"])
				}
				if res := owner.mustRun(t, work, "status", work); !strings.Contains(res.stdout, "1 "+sync.UpToDate) {
					t.Fatalf("status after date pull should be up to date: %s", res)
				}

				meta.Delete("date")
				writeFile(t, doc, []byte(frontmatter.Render(meta, body)))
				owner.patchEntity(t, entity, eid, map[string]any{"date": "2026-10-05"})
				owner.mustRun(t, work, "pull", doc)
				meta, body = readDoc(t, doc)
				if meta.Has("date") {
					t.Fatalf("pull after opt-out must keep date omitted, got %#v", meta.Values)
				}

				meta.Set("date", "2026-09-01")
				writeFile(t, doc, []byte(frontmatter.Render(meta, body)))
				st := owner.mustRun(t, work, "status", doc)
				if !strings.Contains(st.stdout, "metadata: date\n") {
					t.Fatalf("status after re-adding original date should report metadata: date: %s", st)
				}
				rePushed := owner.mustRun(t, work, "push", doc)
				if !strings.Contains(rePushed.stdout, "  date: 2026-09-01\n") {
					t.Fatalf("re-push stdout missing date line: %s", rePushed)
				}
				if got := field(owner.getEntity(t, entity, eid), "date"); got != "2026-09-01" {
					t.Fatalf("remote %s/%d date after re-add push = %q, want 2026-09-01", entity, eid, got)
				}
			})
		}
	})
}
