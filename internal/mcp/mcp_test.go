package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/mcp"
)

type memKeyring struct {
	mu    gosync.Mutex
	items map[string]string
}

func (m *memKeyring) Get(service, user string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.items[service+":"+user]
	if !ok {
		return "", config.ErrNotFound
	}
	return v, nil
}

func (m *memKeyring) Set(service, user, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]string{}
	}
	m.items[service+":"+user] = password
	return nil
}

func (m *memKeyring) Delete(service, user string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, service+":"+user)
	return nil
}

type fakeELab struct {
	srv       *httptest.Server
	mu        gosync.Mutex
	routes    map[string]string
	files     map[int][]byte
	downloads map[int]int
	requests  []string
}

func (f *fakeELab) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	if r.Header.Get("Authorization") != "5-mcp-key" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v2/")
	if r.URL.Query().Get("format") == "binary" {
		var id int
		_, _ = fmt.Sscanf(path[strings.LastIndexByte(path, '/')+1:], "%d", &id)
		data, ok := f.files[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		f.downloads[id]++
		_, _ = w.Write(data)
		return
	}
	body, ok := f.routes[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func (f *fakeELab) downloadCount(id int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.downloads[id]
}

func (f *fakeELab) requestLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func newFake(t *testing.T) *fakeELab {
	t.Helper()
	f := &fakeELab{routes: map[string]string{}, files: map[int][]byte{}, downloads: map[int]int{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func setHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")
	return home
}

func login(t *testing.T, f *fakeELab, kr *memKeyring) {
	t.Helper()
	if err := config.Login("lab", f.srv.URL, config.NewAPIKey("5-mcp-key"), kr, nil); err != nil {
		t.Fatal(err)
	}
}

func connect(t *testing.T, f *fakeELab, kr *memKeyring) *sdk.ClientSession {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	srv := mcp.NewServer(mcp.Options{
		Profile:    "lab",
		Keyring:    kr,
		ClientOpts: []client.Option{client.WithRootCAs(pool)},
		Executable: "/opt/elport/bin/elport",
		Version:    "test",
	})
	st, ct := sdk.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func texts(res *sdk.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func images(res *sdk.CallToolResult) []*sdk.ImageContent {
	var out []*sdk.ImageContent
	for _, c := range res.Content {
		if ic, ok := c.(*sdk.ImageContent); ok {
			out = append(out, ic)
		}
	}
	return out
}

func png(size int) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, size-8)...)
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func upload(id int, name string, size int, hash string) map[string]any {
	u := map[string]any{"id": id, "real_name": name, "long_name": fmt.Sprintf("aa/long-%d", id), "storage": 1}
	if size > 0 {
		u["filesize"] = size
	}
	if hash != "" {
		u["hash"] = hash
		u["hash_algorithm"] = "sha256"
	}
	return u
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestToolsListWithoutLoginAndLazyAuth(t *testing.T) {
	setHome(t)
	f := newFake(t)
	kr := &memKeyring{}
	cs := connect(t, f, kr)

	disc, err := cs.Discover(context.Background(), nil)
	if err != nil || disc.Capabilities == nil || disc.Capabilities.Tools == nil || !strings.Contains(disc.Instructions, "Read-only") {
		t.Fatalf("server/discover without login: %+v %v", disc, err)
	}
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
		if tool.Name == "get_attachment" && !strings.Contains(tool.Description, `["/opt/elport/bin/elport","view","--profile","<Profile>","--attachment-id","<upload_id>","<Entity URL>"]`) {
			t.Errorf("get_attachment description must carry the static save argv: %q", tool.Description)
		}
		if tool.Name == "list_entities" {
			rawSchema := mustJSON(t, tool.InputSchema)
			if !strings.Contains(rawSchema, "Never use tag:") {
				t.Errorf("list_entities schema missing %q: %s", "Never use tag:", rawSchema)
			}
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
			t.Errorf("%s must be annotated read-only and non-destructive", tool.Name)
		}
	}
	for _, want := range []string{"list_entities", "view_entity", "get_attachment", "revisions"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	if len(list.Tools) != 4 {
		t.Errorf("expected 4 tools, got %d", len(list.Tools))
	}

	res := call(t, cs, "list_entities", nil)
	if !res.IsError || !strings.Contains(texts(res), "elport login") || !strings.Contains(texts(res), "elport mcp install") {
		t.Fatalf("unconfigured call should be a tool error with a login hint: %+v %q", res.IsError, texts(res))
	}
	if len(f.requestLog()) != 0 {
		t.Fatalf("unconfigured call must not reach the server: %v", f.requestLog())
	}

	login(t, f, kr)
	f.routes["experiments"] = `[]`
	res = call(t, cs, "list_entities", nil)
	if res.IsError || !strings.Contains(texts(res), "No experiments found (scope team") {
		t.Fatalf("login after start should work without restart and default to team scope: %q", texts(res))
	}
	reqs := f.requestLog()
	if len(reqs) == 0 || !strings.Contains(reqs[len(reqs)-1], "scope=2") {
		t.Fatalf("omitted scope must send scope=2, got %v", reqs)
	}
}

func TestListEntities(t *testing.T) {
	setHome(t)
	f := newFake(t)
	kr := &memKeyring{}
	login(t, f, kr)
	f.routes["items"] = `[{"id":7,"date":"2026-11-20","title":"Buffer\nA","fullname":"Ada","category_title":"Reagent","status_title":"OK","tags_decoded":[{"tag":"PCR"},{"tag":"1,2-x"}],"locked":1},{"id":8,"date":"2026-11-21","title":"Gel","fullname":"Grace"}]`
	cs := connect(t, f, kr)

	res := call(t, cs, "list_entities", map[string]any{"entity": "items", "scope": "team", "query": "gel", "tags": []string{"PCR", "RNA"}, "order": "title", "sort": "asc", "limit": 2, "offset": 4})
	if res.IsError {
		t.Fatal(texts(res))
	}
	out := texts(res)
	item7URL := f.srv.URL + "/database.php?mode=view&id=7"
	item8URL := f.srv.URL + "/database.php?mode=view&id=8"
	for _, want := range []string{
		"- #7 · " + item7URL + " · date 2026-11-20 · Buffer A · Ada · category: Reagent · status: OK · tags: PCR, 1,2-x · locked",
		"- #8 · " + item8URL + " · date 2026-11-21 · Gel · Grace",
		"Repeat the same search with offset 6.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	reqs := f.requestLog()
	last := reqs[len(reqs)-1]
	for _, want := range []string{"scope=2", "limit=2", "offset=4", "q=gel", "order=title", "sort=asc", "tags%5B%5D=PCR", "tags%5B%5D=RNA"} {
		if !strings.Contains(last, want) {
			t.Errorf("search request %q missing %s", last, want)
		}
	}

	f.routes["experiments"] = `[]`
	selfRes := call(t, cs, "list_entities", map[string]any{"scope": "self"})
	if selfRes.IsError || !strings.Contains(f.requestLog()[len(f.requestLog())-1], "scope=1") {
		t.Fatalf("explicit scope=self must send scope=1: %v", f.requestLog())
	}

	res = call(t, cs, "list_entities", map[string]any{"order": "bogus"})
	if !res.IsError {
		t.Fatal("unknown order must be rejected")
	}
	res = call(t, cs, "list_entities", map[string]any{"limit": 500})
	if !res.IsError {
		t.Fatal("limit above 100 must be rejected")
	}
}

func TestViewEntityInlinesImagesWithinBudget(t *testing.T) {
	setHome(t)
	f := newFake(t)
	kr := &memKeyring{}
	login(t, f, kr)

	p1 := png(300 << 10)
	p2 := append([]byte("GIF89a"), bytes.Repeat([]byte{2}, (300<<10)-6)...)
	p3 := append([]byte("RIFF\x00\x00\x00\x00WEBP"), bytes.Repeat([]byte{3}, (200<<10)-12)...)
	i4, i5, i6 := png(64), png(64), png(64)
	f.files = map[int][]byte{
		20: png(800 << 10), 21: p1, 22: []byte("not a jpeg"), 23: png(64), 24: p2, 25: p3, 26: i4, 27: i5, 28: i6, 29: []byte("a,b\n"),
	}
	dataCSV := upload(29, "data.csv", 4, "")
	dataCSV["comment"] = "raw\nspectrum"
	uploads := []any{
		upload(20, "big.png", 800<<10, ""),
		upload(21, "p1.png", 0, sum(p1)),
		upload(22, "bad.jpg", 10, ""),
		upload(23, "sha.png", 64, strings.Repeat("0", 64)),
		upload(24, "p2.gif", 300<<10, ""),
		upload(25, "p3.webp", 0, ""),
		upload(26, "i4.png", 64, ""),
		upload(27, "i5.png", 64, ""),
		upload(28, "i6.png", 64, ""),
		dataCSV,
		upload(30, ".hidden.png", 64, ""),
	}
	var body strings.Builder
	for _, u := range uploads[:9] {
		m := u.(map[string]any)
		fmt.Fprintf(&body, "![x](%s/app/download.php?f=%s&name=%s&storage=1)\n", f.srv.URL, m["long_name"], m["real_name"])
	}
	fmt.Fprintf(&body, "again ![x](%s/app/download.php?f=aa/long-21&name=p1.png&storage=1)\n", f.srv.URL)
	doc := map[string]any{
		"id": 42, "title": "Imaging", "fullname": "Ada", "date": "2026-11-23", "modified_at": "2026-11-24", "content_type": 2,
		"category_title": "Assay", "status_title": "Done", "locked": 0, "body": body.String(), "uploads": uploads,
		"metadata": `{"elabftw":{"secret_meta_key":"secret_meta_val"},"extra_fields":{"Temp":{"type":"number","unit":"C","value":"80","position":2},"Solvent\nMix":{"type":"select","value":["DMSO","H2O"],"position":1},"Notes":{"type":"text","value":"line1\nline2"},"Empty":{"type":"text","value":""}}}`,
		"steps":    []any{map[string]any{"ordering": 1, "finished": 1, "body": "Stain"}},
		"items_links": []any{
			map[string]any{"entityid": 3, "title": "Microscope"},
			map[string]any{"entityid": 4, "title": ""},
		},
		"related_experiments_links": []any{map[string]any{"entityid": 40, "title": "Prep"}},
		"compounds_links": []any{
			map[string]any{"id": 1, "name": "Pd(PPh3)4", "molecular_formula": "C72H60P4Pd", "cas_number": "14221-01-3", "smiles": "c1ccc(cc1)P", "molecular_weight": "999.99", "userid": 88},
		},
		"comments": []any{map[string]any{"fullname": "Grace", "created_at": "2026-11-23 10:00", "modified_at": "2026-11-23 12:00", "comment": "Nice", "email": "grace@pii.example", "orcid": "0000-0002-PII"}},
	}
	f.routes["experiments/42"] = mustJSON(t, doc)
	cs := connect(t, f, kr)

	res := call(t, cs, "view_entity", map[string]any{"id": f.srv.URL + "/experiments.php?mode=view&id=42"})
	if res.IsError {
		t.Fatal(texts(res))
	}
	out := texts(res)
	for _, want := range []string{
		"# Imaging", "- Entity URL: " + f.srv.URL + "/experiments.php?mode=view&id=42", "- Category: Assay", "- Status: Done",
		"## Extra Fields\n\n- Solvent Mix: DMSO, H2O\n- Temp: 80 C\n- Notes: line1 line2\n",
		"----- BEGIN BODY -----\n![x](big.png)", "- [x] Stain",
		"- links to items/3 (" + f.srv.URL + "/database.php?mode=view&id=3): Microscope\n",
		"- links to items/4 (" + f.srv.URL + "/database.php?mode=view&id=4)\n",
		"- linked from experiments/40 (" + f.srv.URL + "/experiments.php?mode=view&id=40): Prep\n",
		"## Linked Compounds\n\n- #1 · Pd(PPh3)4 · C72H60P4Pd · CAS 14221-01-3 · SMILES: c1ccc(cc1)P\n",
		"### Grace · 2026-11-23 10:00 (edited)\n\nNice",
		"upload_id 20 · big.png · 800.0 KiB · referenced in the body; not inlined: exceeds the 700 KiB inline image limit\n",
		"upload_id 21 · p1.png · size unknown · referenced in the body; inlined\n",
		"upload_id 22 · bad.jpg · 10 bytes · referenced in the body; not inlined: content is not a PNG, JPEG, WebP, or GIF image\n",
		"upload_id 23 · sha.png · 64 bytes · referenced in the body; not inlined: attachment sha.png failed SHA-256",
		"upload_id 25 · p3.webp · size unknown · referenced in the body; not inlined: exceeds the 700 KiB image budget; use get_attachment",
		"upload_id 27 · i5.png · 64 bytes · referenced in the body; not inlined: at most 6 images per view; use get_attachment",
		"upload_id 29 · data.csv · 4 bytes · comment: raw spectrum · not referenced in the body",
		"Attachment upload_id 21: p1.png", "Attachment upload_id 24: p2.gif", "Attachment upload_id 26: i4.png",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Index(out, "## Extra Fields") > strings.Index(out, "## Body") {
		t.Errorf("Extra Fields should appear before Body:\n%s", out)
	}
	for _, banned := range []string{"grace@pii.example", "0000-0002-PII", ".hidden.png", "secret_meta_val", "999.99", "molecular_weight"} {
		if strings.Contains(out, banned) {
			t.Errorf("view_entity leaked %q", banned)
		}
	}
	imgs := images(res)
	if len(imgs) != 3 || imgs[0].MIMEType != "image/png" || imgs[1].MIMEType != "image/gif" || imgs[2].MIMEType != "image/png" || !bytes.Equal(imgs[0].Data, p1) {
		t.Fatalf("unexpected inline images: %d", len(imgs))
	}
	total := 0
	for _, img := range imgs {
		total += len(img.Data)
	}
	if total > 700<<10 {
		t.Fatalf("inline images exceed the budget: %d", total)
	}
	for _, id := range []int{20, 27, 28, 29} {
		if n := f.downloadCount(id); n != 0 {
			t.Errorf("upload %d must not be downloaded, got %d", id, n)
		}
	}
	if f.downloadCount(21) != 1 {
		t.Errorf("p1.png referenced twice must be fetched once, got %d", f.downloadCount(21))
	}
	for _, r := range f.requestLog() {
		if !strings.HasPrefix(r, "GET ") {
			t.Errorf("non-GET request %s", r)
		}
	}

	f.routes["experiments/43"] = mustJSON(t, map[string]any{
		"id": 43, "title": "HTML Demo", "content_type": 1, "uploads": []any{},
		"body": `<h2 class="noisy">Objective</h2><p><span style="color:red">Clean</span></p>`,
	})
	htmlRes := call(t, cs, "view_entity", map[string]any{"id": 43})
	htmlOut := texts(htmlRes)
	if htmlRes.IsError || !strings.Contains(htmlOut, "- Format: HTML (converted to Markdown)") || !strings.Contains(htmlOut, `<h2 class="noisy">Objective</h2>`) || !strings.Contains(htmlOut, `<span style="color:red">Clean</span>`) {
		t.Fatalf("html entity view: %q", htmlOut)
	}
}

func TestViewEntityImagesOptionAndSingleImageLimit(t *testing.T) {
	setHome(t)
	f := newFake(t)
	kr := &memKeyring{}
	login(t, f, kr)

	small := png(64)
	huge := png(800 << 10)
	medA := png(500 << 10)
	medB := png(300 << 10)
	f.files = map[int][]byte{
		1: small,
		2: []byte("a,b\n"),
		3: small,
		4: huge,
		5: medA,
		6: medB,
	}
	uploads := []any{
		upload(1, "fig.png", len(small), sum(small)),
		upload(2, "notes.csv", 4, ""),
		upload(3, "unused.png", len(small), sum(small)),
	}
	body := fmt.Sprintf(
		"![fig](%s/app/download.php?f=aa/long-1&name=fig.png&storage=1)\n[notes](%s/app/download.php?f=aa/long-2&name=notes.csv&storage=1)\n",
		f.srv.URL, f.srv.URL,
	)
	f.routes["experiments/50"] = mustJSON(t, map[string]any{
		"id": 50, "title": "Skip Images", "content_type": 2, "body": body, "uploads": uploads,
	})

	limitUploads := []any{
		upload(4, "unknown_big.png", 0, ""),
		upload(5, "medA.png", len(medA), ""),
		upload(6, "medB.png", len(medB), ""),
	}
	limitBody := fmt.Sprintf(
		"![u](%s/app/download.php?f=aa/long-4&name=unknown_big.png&storage=1)\n![a](%s/app/download.php?f=aa/long-5&name=medA.png&storage=1)\n![b](%s/app/download.php?f=aa/long-6&name=medB.png&storage=1)\n",
		f.srv.URL, f.srv.URL, f.srv.URL,
	)
	f.routes["experiments/51"] = mustJSON(t, map[string]any{
		"id": 51, "title": "Limit Check", "content_type": 2, "body": limitBody, "uploads": limitUploads,
	})
	cs := connect(t, f, kr)

	res := call(t, cs, "view_entity", map[string]any{"id": 50, "images": false})
	if res.IsError {
		t.Fatal(texts(res))
	}
	if len(images(res)) != 0 {
		t.Fatalf("images=false must inline zero images, got %d", len(images(res)))
	}
	for _, id := range []int{1, 2, 3} {
		if n := f.downloadCount(id); n != 0 {
			t.Errorf("images=false must not download upload %d, got %d", id, n)
		}
	}
	out := texts(res)
	for _, want := range []string{
		"upload_id 1 · fig.png · 64 bytes · referenced in the body; not inlined: images=false\n",
		"upload_id 2 · notes.csv · 4 bytes · referenced in the body\n",
		"upload_id 3 · unused.png · 64 bytes · not referenced in the body\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	resTrue := call(t, cs, "view_entity", map[string]any{"id": 50, "images": true})
	if resTrue.IsError || len(images(resTrue)) != 1 || f.downloadCount(1) != 1 {
		t.Fatalf("images=true should inline fig.png: err=%v imgs=%d dl=%d", resTrue.IsError, len(images(resTrue)), f.downloadCount(1))
	}

	resLimit := call(t, cs, "view_entity", map[string]any{"id": 51})
	if resLimit.IsError {
		t.Fatal(texts(resLimit))
	}
	limitOut := texts(resLimit)
	for _, want := range []string{
		"upload_id 4 · unknown_big.png · size unknown · referenced in the body; not inlined: exceeds the 700 KiB inline image limit\n",
		"upload_id 5 · medA.png · 500.0 KiB · referenced in the body; inlined\n",
		"upload_id 6 · medB.png · 300.0 KiB · referenced in the body; not inlined: exceeds the 700 KiB image budget; use get_attachment\n",
	} {
		if !strings.Contains(limitOut, want) {
			t.Errorf("missing %q in:\n%s", want, limitOut)
		}
	}
	if len(images(resLimit)) != 1 || f.downloadCount(4) != 1 || f.downloadCount(5) != 1 || f.downloadCount(6) != 0 {
		t.Fatalf("unexpected downloads/inlines: imgs=%d d4=%d d5=%d d6=%d", len(images(resLimit)), f.downloadCount(4), f.downloadCount(5), f.downloadCount(6))
	}
}

func TestGetAttachment(t *testing.T) {
	setHome(t)
	f := newFake(t)
	kr := &memKeyring{}
	login(t, f, kr)

	img := png(1024)
	long := strings.Repeat("é", 70<<10)
	f.files = map[int][]byte{
		1: img, 2: []byte("col\n1\n"), 3: []byte(long), 4: []byte("PK\x03\x04zip"), 5: []byte("x"), 6: []byte("abc\x00def"), 7: png(800 << 10), 9: img,
	}
	uploads := []map[string]any{
		upload(1, "Fig 1.PNG", 1024, sum(img)),
		upload(2, "data.csv", 6, ""),
		upload(3, "long.txt", len(long), ""),
		upload(4, "archive.zip", 7, ""),
		upload(5, "huge.log", 3<<20, ""),
		upload(6, "nul.dat", 7, ""),
		upload(7, "big.png", 0, ""),
		upload(8, ".hidden.txt", 1, ""),
		upload(9, "gel_photo", 1024, sum(img)),
	}
	f.routes["items/9/uploads"] = mustJSON(t, uploads)
	cs := connect(t, f, kr)
	entityURL := f.srv.URL + "/database.php?mode=view&id=9"

	res := call(t, cs, "get_attachment", map[string]any{"id": "9", "entity": "items", "name": "fig 1.png"})
	if res.IsError || len(images(res)) != 1 || images(res)[0].MIMEType != "image/png" || !strings.Contains(texts(res), "Attachment upload_id 1: Fig 1.PNG") {
		t.Fatalf("image attachment: %q", texts(res))
	}

	res = call(t, cs, "get_attachment", map[string]any{"id": "9", "entity": "items", "upload_id": 9})
	if res.IsError || len(images(res)) != 1 || images(res)[0].MIMEType != "image/png" || !strings.Contains(texts(res), "Attachment upload_id 9: gel_photo") {
		t.Fatalf("extensionless image attachment: %q", texts(res))
	}

	res = call(t, cs, "get_attachment", map[string]any{"id": 9, "entity": "items", "upload_id": 2})
	if res.IsError || !strings.Contains(texts(res), "col\n1\n") {
		t.Fatalf("text attachment: %q", texts(res))
	}

	res = call(t, cs, "get_attachment", map[string]any{"id": entityURL, "upload_id": 3})
	out := texts(res)
	if res.IsError || !utf8.ValidString(out) || !strings.Contains(out, fmt.Sprintf("[truncated: showing %d of %d bytes]", 128<<10, len(long))) {
		t.Fatalf("truncated text attachment: %v %q", res.IsError, out[len(out)-400:])
	}
	header := "Attachment upload_id 3\nEntity URL: " + entityURL + "\nProfile: lab\nName: long.txt\n"
	if !strings.HasPrefix(out, header) || strings.Index(out, "[truncated:") > strings.Index(out, "é") {
		t.Fatalf("truncated output must state its facts before the untrusted content: %q", out[:400])
	}
	if strings.Contains(out, "/opt/elport/bin/elport") || strings.Contains(out, "execute") {
		t.Fatalf("tool results must not carry run instructions: %q", out[:400])
	}

	for _, tc := range []struct {
		id       int
		download bool
	}{{4, false}, {5, false}, {6, true}, {7, true}} {
		res = call(t, cs, "get_attachment", map[string]any{"id": "9", "entity": "items", "upload_id": tc.id})
		out = texts(res)
		want := fmt.Sprintf("Attachment upload_id %d\nEntity URL: %s\nProfile: lab\nName: ", tc.id, entityURL)
		if res.IsError || !strings.HasPrefix(out, want) || !strings.Contains(out, "\nNot returned inline: ") || len(images(res)) != 0 {
			t.Errorf("upload %d fallback: %q", tc.id, out)
		}
		if strings.Contains(out, "/opt/elport/bin/elport") || strings.Contains(out, "execute") {
			t.Errorf("tool results must not carry run instructions: %q", out)
		}
		if got := f.downloadCount(tc.id) > 0; got != tc.download {
			t.Errorf("upload %d downloaded=%v, want %v", tc.id, got, tc.download)
		}
	}

	res = call(t, cs, "get_attachment", map[string]any{"id": "9", "entity": "items", "name": ".hidden.txt"})
	if !res.IsError || !strings.Contains(texts(res), "upload_id 1 Fig 1.PNG") {
		t.Fatalf("hidden Attachment must be refused with the available list: %q", texts(res))
	}
	res = call(t, cs, "get_attachment", map[string]any{"id": "9", "entity": "items"})
	if !res.IsError {
		t.Fatal("upload_id or name is required")
	}
	res = call(t, cs, "get_attachment", map[string]any{"id": entityURL, "entity": "experiments", "upload_id": 1})
	if !res.IsError || !strings.Contains(texts(res), "entity mismatch") {
		t.Fatalf("URL/entity mismatch must fail: %q", texts(res))
	}
	res = call(t, cs, "get_attachment", map[string]any{"id": "https://other.example.test/database.php?mode=view&id=9", "upload_id": 1})
	if !res.IsError || !strings.Contains(texts(res), "does not match configured server") {
		t.Fatalf("foreign URL must fail: %q", texts(res))
	}
}

func TestRevisions(t *testing.T) {
	setHome(t)
	f := newFake(t)
	kr := &memKeyring{}
	login(t, f, kr)
	f.routes["experiments/5/revisions"] = `[{"id":12,"created_at":"2026-11-23 10:00:00","fullname":"Ada"},{"id":13,"created_at":"2026-11-24 10:00:00","fullname":"Grace"}]`
	f.routes["experiments/5/revisions/12"] = `{"id":12,"body":"old *body*\n<!-- kept -->\n"}`
	cs := connect(t, f, kr)

	res := call(t, cs, "revisions", map[string]any{"id": "5"})
	if res.IsError || !strings.Contains(texts(res), "- revision_id 12 · 2026-11-23 10:00:00 · Ada") || !strings.Contains(texts(res), "- revision_id 13") {
		t.Fatalf("revision list: %q", texts(res))
	}
	res = call(t, cs, "revisions", map[string]any{"id": "5", "revision_id": 12})
	if res.IsError || texts(res) != "old *body*\n<!-- kept -->\n" {
		t.Fatalf("revision body must be verbatim: %q", texts(res))
	}

	f.routes["experiments/5/revisions/99"] = `{"id":99,"body":"` + strings.Repeat("<", 3<<20) + `"}`
	res = call(t, cs, "revisions", map[string]any{"id": "5", "revision_id": 99})
	if !res.IsError || !strings.Contains(texts(res), "exceeds") {
		t.Fatalf("oversized serialized result must return tool error: isErr=%v text=%q", res.IsError, texts(res))
	}
}

func TestRunWritesOnlyJSONRPCToStdout(t *testing.T) {
	home := setHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- mcp.Run(context.Background(), mcp.Options{Profile: "lab", Keyring: &memKeyring{}}, inR, outW)
		_ = outW.Close()
	}()
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"view_entity","arguments":{"id":"1"}}}`,
	}
	go func() {
		for _, r := range requests {
			_, _ = io.WriteString(inW, r+"\n")
		}
	}()
	var out strings.Builder
	scanner := bufio.NewScanner(outR)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for responses := 0; responses < 3 && scanner.Scan(); {
		line := scanner.Text()
		out.WriteString(line + "\n")
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line is not JSON-RPC: %q", line)
		}
		if _, ok := msg["id"]; ok {
			responses++
		}
	}
	_ = inW.Close()
	go func() { _, _ = io.Copy(io.Discard, outR) }()
	<-done
	if !strings.Contains(out.String(), `"list_entities"`) || !strings.Contains(out.String(), "elport login") {
		t.Fatalf("missing tools/list or login hint: %s", out.String())
	}
}

func TestToolCallsReuseTLSConnectionButResolveCredentialsEachCall(t *testing.T) {
	setHome(t)
	var newConns atomic.Int32
	var accepted atomic.Value
	accepted.Store("5-mcp-key")
	var authMu gosync.Mutex
	var auths []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authMu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		authMu.Unlock()
		if r.Header.Get("Authorization") != accepted.Load().(string) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/v2/experiments" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f := &fakeELab{srv: srv}
	kr := &memKeyring{}
	login(t, f, kr)
	cs := connect(t, f, kr)
	lastAuth := func() string {
		authMu.Lock()
		defer authMu.Unlock()
		return auths[len(auths)-1]
	}

	for range 2 {
		if res := call(t, cs, "list_entities", nil); res.IsError {
			t.Fatalf("list_entities: %q", texts(res))
		}
	}
	accepted.Store("6-rotated-key")
	if err := config.Login("lab", srv.URL, config.NewAPIKey("6-rotated-key"), kr, nil); err != nil {
		t.Fatal(err)
	}
	if res := call(t, cs, "list_entities", nil); res.IsError || lastAuth() != "6-rotated-key" {
		t.Fatalf("rotated key must apply on the next call: err=%v auth=%q %q", res.IsError, lastAuth(), texts(res))
	}
	if got := newConns.Load(); got != 1 {
		t.Fatalf("consecutive tool calls must reuse one TLS connection, got %d new connections", got)
	}

	if _, err := config.Logout("lab", kr); err != nil {
		t.Fatal(err)
	}
	authMu.Lock()
	before := len(auths)
	authMu.Unlock()
	res := call(t, cs, "list_entities", nil)
	authMu.Lock()
	after := len(auths)
	authMu.Unlock()
	if !res.IsError || !strings.Contains(texts(res), "elport login") || after != before {
		t.Fatalf("logout must take effect on the next call without reaching the server: err=%v requests=%d->%d %q", res.IsError, before, after, texts(res))
	}
}
