package sync_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/sync"
)

func setupHTMLDoc(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, "report.md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHTMLDefaultCreatePushRepushAndNoOpAttachmentCheck(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	figA := []byte("fig-a-bytes")
	figB := []byte("fig-b-bytes")
	if err := os.WriteFile(filepath.Join(dir, "fig.png"), figA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "t"), []byte("do-not-upload"), 0o644); err != nil {
		t.Fatal(err)
	}

	docPath := setupHTMLDoc(t, dir, strings.Join([]string{
		"---",
		"title: HTML Default Demo",
		"---",
		"",
		"Math $a*b*c$ and $x_{[1]}(t)$ and price \\$100 and ~~old~~.",
		"",
		`<figure><img src="fig.png" width="80%"><figcaption>Plot</figcaption></figure>`,
		"",
	}, "\n"))

	api := newWriteFakeAPI()
	api.info = map[string]any{"elabftw_version": "6.0.9"}
	cfg := testConfig()

	var out, errBuf bytes.Buffer
	res, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf)
	if err != nil {
		t.Fatalf("first default HTML push failed: %v (stderr=%q)", err, errBuf.String())
	}
	if !strings.Contains(res, "pushed") || !strings.Contains(out.String(), "body updated (html)") {
		t.Fatalf("unexpected push output: res=%q out=%q", res, out.String())
	}
	if strings.Contains(errBuf.String(), "strips raw HTML") {
		t.Errorf("WarnRawHTMLOnV6 must be suppressed in html format, got %q", errBuf.String())
	}
	for _, name := range api.uploaded {
		if name == "t" {
			t.Fatalf("file 't' inside $x_{[1]}(t)$ must not be uploaded")
		}
	}
	if len(api.createdCTs) != 1 || api.createdCTs[0] != 1 {
		t.Fatalf("expected Create content_type=1, got %v", api.createdCTs)
	}
	if len(api.patches) != 1 || api.patches[0]["content_type"] != 1 {
		t.Fatalf("PATCH content_type = %#v, want 1", api.patches)
	}
	meta, _, err := frontmatter.Parse(mustRead(t, docPath))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Has("format") {
		t.Fatalf("first push with omitted format must not write format: into frontmatter, got %#v", meta.Values)
	}

	saved, err := state.Load("https://e.example", "experiments", "42")
	if err != nil || sync.SavedContentType(saved) != 1 {
		t.Fatalf("expected saved content_type=1, got %#v (err=%v)", saved, err)
	}

	out.Reset()
	errBuf.Reset()
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("unchanged HTML push failed: %v", err)
	}
	if len(api.patches) != 1 {
		t.Fatalf("expected unchanged push to skip PATCH, got %d patches", len(api.patches))
	}

	sumB := sha256.Sum256(figB)
	api.uploads["experiments/42"] = append(api.uploads["experiments/42"], map[string]any{
		"id":             json.Number("200"),
		"real_name":      "fig.png",
		"long_name":      "cd/200-fig.png",
		"storage":        1,
		"hash_algorithm": "sha256",
		"hash":           hex.EncodeToString(sumB[:]),
	})
	if err := os.WriteFile(filepath.Join(dir, "fig.png"), figB, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("push after switching to second existing upload failed: %v", err)
	}
	if len(api.patches) != 2 {
		t.Fatalf("expected PATCH when selected attachment URL changed from upload A to B, got %d patches", len(api.patches))
	}
	if !strings.Contains(api.patches[1]["body"].(string), "200-fig.png") {
		t.Errorf("expected second PATCH to reference 200-fig.png, got %q", api.patches[1]["body"])
	}
}

func TestHTMLBidirectionalPullMergeForceLockAndTinyMCENoise(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := setupHTMLDoc(t, dir, "---\ntitle: BiDir\n---\n\n# Intro\n\n<!-- keep comment -->\nFirst paragraph.\n\nSecond paragraph.\n")
	api := newWriteFakeAPI()
	cfg := testConfig()
	var out, errBuf bytes.Buffer

	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("initial push: %v", err)
	}

	origStored := api.entities["experiments/42"]["body"].(string)
	api.entities["experiments/42"]["body"] = strings.Replace(origStored, "<p>Second paragraph.</p>", "<p>Second\nparagraph.</p>", 1)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Status(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
		t.Fatalf("status on TinyMCE whitespace noise: %v", err)
	}
	if !strings.Contains(out.String(), "remote: unchanged") {
		t.Fatalf("TinyMCE whitespace noise should be treated as unchanged, got:\n%s", out.String())
	}

	api.entities["experiments/42"]["body"] = strings.Replace(origStored, "<p>Second paragraph.</p>", "<p>Second edited in Web UI.</p>", 1)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
		t.Fatalf("clean pull preserving untouched comment block failed: %v", err)
	}
	afterPull := mustRead(t, docPath)
	if !strings.Contains(afterPull, "<!-- keep comment -->") || !strings.Contains(afterPull, "Second edited in Web UI.") {
		t.Fatalf("pull did not preserve comment or update edited block:\n%s", afterPull)
	}

	api.entities["experiments/42"]["body"] = strings.Replace(api.entities["experiments/42"]["body"].(string), "<p>First paragraph.</p>", "<p>First edited in Web UI.</p>", 1)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err == nil {
		t.Fatal("expected lossy-replacement conflict when Web UI edits block containing local HTML comment")
	}
	if _, err := os.Stat(sync.SidecarPath(docPath)); err != nil {
		t.Fatalf("expected .remote.md sidecar on lossy conflict: %v", err)
	}
	if _, err := os.Stat(sync.BaseSidecarPath(docPath)); err != nil {
		t.Fatalf("expected .base.md sidecar on lossy conflict: %v", err)
	}

	out.Reset()
	if err := sync.Merge(context.Background(), docPath, cfg, "", true, &out); err != nil {
		t.Fatalf("merge --resolved on HTML working copy failed: %v", err)
	}
	savedAfterMerge, _ := state.Load("https://e.example", "experiments", "42")
	if sync.SavedContentType(savedAfterMerge) != 1 {
		t.Fatalf("merge must preserve pending_remote_ct=1, got %#v", savedAfterMerge)
	}

	api.entities["experiments/42"]["body"] = "<p>Divergent web edit</p>\n"
	api.entities["experiments/42"]["locked"] = 1
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("expected locked refusal even with --force, got %v", err)
	}
	api.entities["experiments/42"]["locked"] = 0
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("push --force on unlocked HTML entity failed: %v", err)
	}
}

func TestHTMLNoBaseAdoptionAndExplicitFormatSwitch(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("png-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := setupHTMLDoc(t, dir, "---\ntitle: Adopt\n---\n\nHello ![fig](fig.png)\n")
	api := newWriteFakeAPI()
	cfg := testConfig()
	var out, errBuf bytes.Buffer

	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("machine 1 push: %v", err)
	}
	origDoc := mustRead(t, docPath)

	setIsolatedHome(t)
	out.Reset()
	errBuf.Reset()
	if summary, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil || summary != sync.UpToDate {
		t.Fatalf("machine 2 pull no-base adoption failed: summary=%q err=%v", summary, err)
	}
	if mustRead(t, docPath) != origDoc {
		t.Fatal("no-base adoption must not rewrite local document body")
	}

	setIsolatedHome(t)
	patchesBefore := len(api.patches)
	out.Reset()
	errBuf.Reset()
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("machine 2 push no-base adoption failed: %v", err)
	}
	if len(api.patches) != patchesBefore {
		t.Fatalf("machine 2 no-base adoption push should skip PATCH, got %d new patch(es)", len(api.patches)-patchesBefore)
	}

	switched := strings.Replace(origDoc, "title: Adopt\n", "title: Adopt\nformat: markdown\n", 1)
	if err := os.WriteFile(docPath, []byte(switched), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "format switch requires confirmation") {
		t.Fatalf("expected format switch confirmation error without --yes, got %v", err)
	}
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{AssumeYes: true, WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("explicit format switch with --yes failed: %v", err)
	}
	if api.entities["experiments/42"]["content_type"] != 2 {
		t.Fatalf("expected server content_type=2 after switch, got %#v", api.entities["experiments/42"]["content_type"])
	}
}

func TestHTMLSecurityRemoteLinkedPathsNeverAuthorizeUploadOrDocLink(t *testing.T) {
	setIsolatedHome(t)
	root := t.TempDir()
	docDir := filepath.Join(root, "exp1")
	otherDir := filepath.Join(root, "other")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docDir, "secret.csv"), []byte("topsecret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "report.md"), []byte("---\nid: 99\nentity: experiments\nprofile: test\ntitle: Other\n---\n\nsecret doc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		remoteHTML string
	}{
		{"figure_figcaption_md_link", "<figure><figcaption>[x](secret.csv)</figcaption></figure>\n"},
		{"styled_p_md_image", "<p style=\"color:red;\">![x](secret.csv)</p>\n"},
		{"styled_p_doc_link", "<p style=\"color:red;\">[doc](../other/report.md)</p>\n"},
		{"anchor_to_local_doc", "<p><a href=\"../other/report.md\">doc</a></p>\n"},
		{"backtick_img_secret", "<p>`<img src=\"secret.csv\">`</p>\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setIsolatedHome(t)
			docPath := setupHTMLDoc(t, docDir, "---\nid: 50\nentity: experiments\nprofile: test\ntitle: Sec\n---\n")
			api := newWriteFakeAPI()
			api.entities["experiments/50"] = map[string]any{
				"id":           json.Number("50"),
				"title":        "Sec",
				"body":         tc.remoteHTML,
				"content_type": 1,
				"userid":       json.Number("1"),
				"team":         json.Number("7"),
			}
			cfg := testConfig()
			var out, errBuf bytes.Buffer
			if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
				t.Fatalf("Pull failed: %v", err)
			}
			out.Reset()
			errBuf.Reset()
			if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{Force: true, WorkDir: root}, &out, &errBuf); err != nil {
				t.Fatalf("Push after Pull failed: %v", err)
			}
			for _, u := range api.uploaded {
				if u == "secret.csv" {
					t.Fatalf("secret.csv must NEVER be uploaded from remote HTML %q", tc.remoteHTML)
				}
			}
			if len(api.addedLinks) > 0 {
				t.Fatalf("remote HTML %q must NEVER trigger AddLink, got %v", tc.remoteHTML, api.addedLinks)
			}
		})
	}
}

func TestHTMLRelinkPreservesSubdirAndParentPathsAndSkipsDuplicateDownload(t *testing.T) {
	setIsolatedHome(t)
	root := t.TempDir()
	docDir := filepath.Join(root, "exp2")
	figsDir := filepath.Join(docDir, "figs")
	sharedDir := filepath.Join(root, "shared")
	otherDir := filepath.Join(root, "exp12")
	for _, d := range []string{figsDir, sharedDir, otherDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	figBytes := []byte("subdir-fig-bytes")
	sharedBytes := []byte("shared-fig-bytes")
	if err := os.WriteFile(filepath.Join(figsDir, "b.png"), figBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "fig.png"), sharedBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".elport.toml"), []byte("default_profile = \"test\"\n[profiles.test]\nbase_url = \"https://e.example\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "report.md"), []byte("---\nid: 12\nentity: experiments\nprofile: test\ntitle: Prev\n---\n\nprev\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	docPath := setupHTMLDoc(t, docDir, strings.Join([]string{
		"---",
		"title: Relink",
		"---",
		"",
		"![b](figs/b.png)",
		"",
		"![s](../shared/fig.png)",
		"",
		"See [prev](../exp12/report.md).",
		"",
		"Tail line.",
		"",
	}, "\n"))

	api := newWriteFakeAPI()
	cfg := testConfig()
	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: root}, &out, &errBuf); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	stored := api.entities["experiments/42"]["body"].(string)
	stored = strings.ReplaceAll(stored, "https://e.example/app/download.php?", "app/download.php?")
	stored = strings.ReplaceAll(stored, "https://e.example/experiments.php?mode=view&amp;id=12", "experiments.php?id=12&amp;mode=view")
	stored = strings.Replace(stored, "<p>Tail line.</p>", "<p>Tail edited in Web UI.</p>", 1)
	api.entities["experiments/42"]["body"] = stored

	out.Reset()
	errBuf.Reset()
	if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	pulled := mustRead(t, docPath)
	for _, want := range []string{"figs/b.png", "../shared/fig.png", "../exp12/report.md", "Tail edited in Web UI."} {
		if !strings.Contains(pulled, want) {
			t.Errorf("missing %q after pull:\n%s", want, pulled)
		}
	}
	if _, err := os.Stat(filepath.Join(docDir, "b.png")); err == nil {
		t.Fatal("pull must not download duplicate b.png into docDir root when figs/b.png matches SHA-256")
	}
	if _, err := os.Stat(filepath.Join(docDir, "fig.png")); err == nil {
		t.Fatal("pull must not download duplicate fig.png into docDir root when ../shared/fig.png matches SHA-256")
	}
}

func TestHTMLPostPatchServerLossWarning(t *testing.T) {
	setIsolatedHome(t)
	dir := t.TempDir()
	docPath := setupHTMLDoc(t, dir, "---\ntitle: Loss\n---\n\n<p id=\"intro\">Hello</p>\n")
	api := newWriteFakeAPI()
	api.patchTransform = func(doc map[string]any) map[string]any {
		doc["body"] = "<p>Hello</p>\n"
		return doc
	}
	cfg := testConfig()
	var out, errBuf bytes.Buffer
	if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if !strings.Contains(errBuf.String(), "server modified or stripped unsupported HTML") {
		t.Fatalf("expected server-loss warning on stderr, got %q", errBuf.String())
	}
	saved, _ := state.Load("https://e.example", "experiments", "42")
	if saved["remote_base"] != "<p>Hello</p>\n" {
		t.Fatalf("expected storedBody saved as remote_base, got %#v", saved["remote_base"])
	}
}

func TestHTMLLossyConflictNonResolvedMergePreservesCommentCaptionAndAttrs(t *testing.T) {
	cases := []struct {
		name            string
		localBody       string
		storedTransform func(string) string
		webEdit         func(string) string
		mustKeepLocal   string
		mustKeepRemote  string
		withFig         bool
	}{
		{
			name:            "comment",
			localBody:       "# Intro\n\n<!-- keep me -->\nfirst\n\ntail\n",
			storedTransform: func(s string) string { return strings.Replace(s, "<!-- keep me -->\n", "", 1) },
			webEdit:         func(s string) string { return strings.Replace(s, "<p>first</p>", "<p>second</p>", 1) },
			mustKeepLocal:   "<!-- keep me -->",
			mustKeepRemote:  "second",
		},
		{
			name:            "img_alt_caption",
			localBody:       "![My caption](fig.png) first\n",
			storedTransform: func(s string) string { return strings.Replace(s, `alt="My caption"`, `alt=""`, 1) },
			webEdit:         func(s string) string { return strings.Replace(s, " first</p>", " second</p>", 1) },
			mustKeepLocal:   "![My caption](fig.png)",
			mustKeepRemote:  "second",
			withFig:         true,
		},
		{
			name:            "stripped_style_attr",
			localBody:       "<p style=\"padding:4px\">first</p>\n",
			storedTransform: func(s string) string { return "<p>first</p>\n" },
			webEdit:         func(s string) string { return "<p>second</p>\n" },
			mustKeepLocal:   `<p style="padding:4px">first</p>`,
			mustKeepRemote:  "second",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setIsolatedHome(t)
			dir := t.TempDir()
			if tc.withFig {
				if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("fig-bytes"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			docPath := setupHTMLDoc(t, dir, "---\ntitle: LossyMerge\n---\n\n"+tc.localBody)
			api := newWriteFakeAPI()
			api.patchTransform = func(doc map[string]any) map[string]any {
				if b, ok := doc["body"].(string); ok {
					doc["body"] = tc.storedTransform(b)
				}
				return doc
			}
			cfg := testConfig()
			var out, errBuf bytes.Buffer
			if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
				t.Fatalf("Push failed: %v", err)
			}
			api.entities["experiments/42"]["body"] = tc.webEdit(api.entities["experiments/42"]["body"].(string))

			out.Reset()
			errBuf.Reset()
			if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err == nil {
				t.Fatal("expected Pull to raise lossy conflict")
			}

			out.Reset()
			mergeErr := sync.Merge(context.Background(), docPath, cfg, "", false, &out)
			if mergeErr == nil || !strings.Contains(mergeErr.Error(), "conflict(s) remain") {
				t.Fatalf("expected non-resolved merge to emit conflict markers, got err=%v out=%q\ndoc:\n%s", mergeErr, out.String(), mustRead(t, docPath))
			}
			merged := mustRead(t, docPath)
			for _, want := range []string{"<<<<<<< ", ">>>>>>> ", tc.mustKeepLocal, tc.mustKeepRemote} {
				if !strings.Contains(merged, want) {
					t.Errorf("merged document missing %q:\n%s", want, merged)
				}
			}
		})
	}
}

func TestSecurityIgnoredDocumentAddLinkBlockedAndStaleDocLinksNotUploaded(t *testing.T) {
	t.Run("ignored_document_addlink_blocked", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".elportignore"), []byte("other.md\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "other.md"), []byte("---\nid: 99\nentity: experiments\nprofile: test\ntitle: Ignored\n---\n\nhidden\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\nid: 50\nentity: experiments\nprofile: test\ntitle: Host\n---\n")
		api := newWriteFakeAPI()
		api.entities["experiments/50"] = map[string]any{
			"id":           json.Number("50"),
			"title":        "Host",
			"body":         `<p><a href="other.md">doc</a></p>` + "\n",
			"content_type": 1,
			"userid":       json.Number("1"),
			"team":         json.Number("7"),
		}
		cfg := testConfig()
		cfg.IgnoreLayers = append(cfg.IgnoreLayers, config.IgnoreLayer{Patterns: []string{"other.md"}})
		var out, errBuf bytes.Buffer
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push failed: %v", err)
		}
		if len(api.addedLinks) > 0 {
			t.Fatalf("ignored remote-linked Document must NEVER trigger AddLink, got %v", api.addedLinks)
		}
	})

	t.Run("stale_doc_links_never_upload_replaced_file", func(t *testing.T) {
		setIsolatedHome(t)
		root := t.TempDir()
		docDir := filepath.Join(root, "exp1")
		if err := os.MkdirAll(docDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".elport.toml"), []byte("default_profile = \"test\"\n[profiles.test]\nbase_url = \"https://e.example\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		otherPath := filepath.Join(docDir, "other.md")
		if err := os.WriteFile(otherPath, []byte("---\nid: 99\nentity: experiments\nprofile: test\ntitle: Other\n---\n\noriginal\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, docDir, "---\ntitle: Main\n---\n\nSee [other](other.md).\n\nTail.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: root}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push failed: %v", err)
		}

		if err := os.WriteFile(otherPath, []byte("sensitive non-document content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		api.entities["experiments/42"]["body"] = strings.Replace(api.entities["experiments/42"]["body"].(string), "See <a", "Updated see <a", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		pulled := mustRead(t, docPath)
		if strings.Contains(pulled, "(other.md)") {
			t.Fatalf("stale doc_links must not relink plain text file other.md:\n%s", pulled)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: root}, &out, &errBuf); err != nil {
			t.Fatalf("Push after Pull failed: %v", err)
		}
		for _, name := range api.uploaded {
			if name == "other.md" {
				t.Fatal("stale doc_links caused other.md to be uploaded as an Attachment")
			}
		}
	})
}

func TestPushPrePatchReGetForcePendingCreateAndNoBaseMetaSafety(t *testing.T) {
	t.Run("body_only_force_push_refuses_concurrent_edit_and_lock", func(t *testing.T) {
		for _, lockRace := range []bool{false, true} {
			setIsolatedHome(t)
			dir := t.TempDir()
			docPath := setupHTMLDoc(t, dir, "---\ntitle: Race\n---\n\nInitial body.\n")
			api := newWriteFakeAPI()
			cfg := testConfig()
			var out, errBuf bytes.Buffer
			if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
				t.Fatalf("initial push: %v", err)
			}
			edited := strings.Replace(mustRead(t, docPath), "Initial body.", "Local body edit.", 1)
			if err := os.WriteFile(docPath, []byte(edited), 0o644); err != nil {
				t.Fatal(err)
			}
			patchesBefore := len(api.patches)
			gets := 0
			api.onGet = func(entity string, eid int) {
				gets++
				if gets == 2 {
					if lockRace {
						api.entities["experiments/42"]["locked"] = 1
					} else {
						api.entities["experiments/42"]["body"] = "<p>Concurrent web edit.</p>\n"
					}
				}
			}
			_, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{Force: true, WorkDir: dir}, &out, &errBuf)
			if err == nil {
				t.Fatalf("expected --force push to refuse mid-push race (lockRace=%v)", lockRace)
			}
			if len(api.patches) != patchesBefore {
				t.Fatalf("must not PATCH after mid-push race (lockRace=%v)", lockRace)
			}
		}
	})

	t.Run("pending_create_retry_detects_web_edit_after_patch_fail", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := setupHTMLDoc(t, dir, "---\ntitle: CreateRace\n---\n\nHello.\n")
		api := newWriteFakeAPI()
		api.failPatchOnce = true
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err == nil {
			t.Fatal("expected initial push to fail at PATCH")
		}
		api.entities["experiments/42"]["body"] = "<p>Collaborator edit.</p>\n"
		patchesBefore := len(api.patches)
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "remote changed") {
			t.Fatalf("expected conflict on pending_create retry after collaborator edit, got %v", err)
		}
		if len(api.patches) != patchesBefore {
			t.Fatal("must not overwrite collaborator edit on pending_create retry")
		}
		saved, _ := state.Load("https://e.example", "experiments", "42")
		if saved["pending_create"] == true {
			t.Fatalf("pending_create must be cleared after conflict, got %#v", saved)
		}
	})

	t.Run("no_base_push_refuses_stale_local_metadata_overwrite", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := setupHTMLDoc(t, dir, "---\ntitle: Old Title\n---\n\nSame body.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("machine 1 push: %v", err)
		}
		api.entities["experiments/42"]["title"] = "Web Edited Title"
		setIsolatedHome(t)
		patchesBefore := len(api.patches)
		_, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "base unavailable") {
			t.Fatalf("expected no-base push with stale title to refuse, got %v", err)
		}
		if len(api.patches) != patchesBefore {
			t.Fatal("no-base push must not overwrite remote metadata without --force")
		}
	})
}

func TestPullUnchangedHTMLRestoresMissingAttachmentAndRefusesModeOnlyFlip(t *testing.T) {
	t.Run("unchanged_html_pull_restores_deleted_attachment", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figPath := filepath.Join(dir, "fig.png")
		if err := os.WriteFile(figPath, []byte("fig-png-payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: Restore\n---\n\nSee ![a](fig.png).\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push failed: %v", err)
		}
		if err := os.Remove(figPath); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		restored, err := os.ReadFile(figPath)
		if err != nil {
			t.Fatalf("expected deleted fig.png to be restored on unchanged HTML pull: %v", err)
		}
		if string(restored) != "fig-png-payload" {
			t.Fatalf("restored fig.png content = %q, want %q", restored, "fig-png-payload")
		}
	})

	t.Run("mode_only_remote_flip_refused_even_with_explicit_format", func(t *testing.T) {
		for _, tc := range []struct {
			format string
			flipCT int
		}{
			{"markdown", 1},
			{"html", 2},
		} {
			setIsolatedHome(t)
			dir := t.TempDir()
			docPath := setupHTMLDoc(t, dir, "---\ntitle: Flip\nformat: "+tc.format+"\n---\n\nHello **world**.\n")
			api := newWriteFakeAPI()
			cfg := testConfig()
			var out, errBuf bytes.Buffer
			if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
				t.Fatalf("Push (%s) failed: %v", tc.format, err)
			}
			before := mustRead(t, docPath)
			api.entities["experiments/42"]["content_type"] = tc.flipCT
			out.Reset()
			errBuf.Reset()
			_, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf)
			if err == nil || !strings.Contains(err.Error(), "mode mismatch") {
				t.Fatalf("expected mode mismatch error on mode-only remote flip (%s -> ct=%d), got %v", tc.format, tc.flipCT, err)
			}
			if mustRead(t, docPath) != before {
				t.Fatalf("local Document must remain untouched on mode mismatch (%s)", tc.format)
			}
		}
	})

	t.Run("stale_doc_ref_in_preserved_block_retains_entity_url_and_never_uploads_replacement", func(t *testing.T) {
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
		if err := os.WriteFile(otherPath, []byte("---\nid: 99\nentity: experiments\nprofile: test\n---\n\nother\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: Main\n---\n\nSee [other](other.md) here.\n\nTail text.\n")
		api := newWriteFakeAPI()
		api.entities["experiments/99"] = map[string]any{"body": "<p>other</p>", "content_type": 1, "title": "Other"}
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.WriteFile(otherPath, []byte("plain replacement secret\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "Tail text.", "Tail edited.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		pulled := mustRead(t, docPath)
		if strings.Contains(pulled, "(other.md)") {
			t.Fatalf("expected stale preserved doc link to revert to entity URL, got:\n%s", pulled)
		}
		if !strings.Contains(pulled, "experiments.php?mode=view&id=99") {
			t.Fatalf("expected entity URL in preserved block, got:\n%s", pulled)
		}
		updated := strings.Replace(pulled, "Tail edited.", "Tail local.", 1)
		if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		api.attempted = nil
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("second Push: %v", err)
		}
		if len(api.attempted) != 0 {
			t.Fatalf("replacement non-Document other.md must never be uploaded, attempted=%v", api.attempted)
		}
	})

	t.Run("deleted_nested_fig_updates_preserved_block_to_placed_basename", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figsDir := filepath.Join(dir, "figs")
		if err := os.MkdirAll(figsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedFig := filepath.Join(figsDir, "fig.png")
		if err := os.WriteFile(nestedFig, []byte("nested-png-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: Nested\n---\n\n![chart](figs/fig.png)\n\nTail text.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(nestedFig); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "Tail text.", "Tail edited.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "fig.png")); err != nil {
			t.Fatalf("expected fig.png downloaded into docDir: %v", err)
		}
		pulled := mustRead(t, docPath)
		if strings.Contains(pulled, "figs/fig.png") || !strings.Contains(pulled, "![chart](fig.png)") {
			t.Fatalf("expected preserved block to point to placed fig.png, got:\n%s", pulled)
		}
		updated := strings.Replace(pulled, "Tail edited.", "Tail local.", 1)
		if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		api.attempted = nil
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("second Push: %v", err)
		}
		finalBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		if !strings.Contains(finalBody, "app/download.php?") || strings.Contains(finalBody, "figs/fig.png") {
			t.Fatalf("expected server attachment URL preserved on next push, got:\n%s", finalBody)
		}
	})

	t.Run("multi_html_block_chunk_preserves_setext_heading_and_raw_paragraphs", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := setupHTMLDoc(t, dir, "---\ntitle: MultiBlock\n---\n\nHeading\n=======\n\n<p>first raw</p>\n<p>second raw</p>\n\nTail text.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "Tail text.", "Tail edited.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		pulled := mustRead(t, docPath)
		if !strings.Contains(pulled, "Heading\n=======") || !strings.Contains(pulled, "<p>first raw</p>\n<p>second raw</p>") {
			t.Fatalf("expected Setext heading and multi-paragraph raw HTML block preserved, got:\n%s", pulled)
		}
	})

	t.Run("permission_narrowing_refuses_concurrent_lock_before_mutating_permissions", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figPath := filepath.Join(dir, "new.png")
		if err := os.WriteFile(figPath, []byte("new-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 42\nentity: experiments\nprofile: test\ntitle: NarrowLock\nread: owner\n---\n\n![](new.png)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.entities["experiments/42"] = map[string]any{
			"id":            42,
			"title":         "NarrowLock",
			"body":          "<p>old</p>",
			"content_type":  1,
			"userid":        json.Number("1"),
			"team":          json.Number("7"),
			"canread_base":  30,
			"canwrite_base": 20,
		}
		cfg := testConfig()
		if err := sync.SaveState("https://e.example", "experiments", 42, docPath, map[string]any{
			"remote_base":  "<p>old</p>",
			"local_base":   "old\n",
			"content_type": 1,
			"meta_base":    map[string]any{"title": "NarrowLock", "read": "team"},
		}); err != nil {
			t.Fatal(err)
		}
		gets := 0
		api.onGet = func(entity string, eid int) {
			gets++
			if gets == 2 {
				api.entities["experiments/42"]["locked"] = 1
			}
		}
		var out, errBuf bytes.Buffer
		_, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), "locked") {
			t.Fatalf("expected locked refusal, got %v", err)
		}
		if len(api.patches) != 0 {
			t.Fatalf("expected zero PATCH calls when locked before narrowing, got patches=%v", api.patches)
		}
		if gotRead := api.entities["experiments/42"]["canread_base"]; gotRead != 30 {
			t.Fatalf("canread_base mutated despite lock refusal: got %v, want 30", gotRead)
		}
	})

	t.Run("multiple_aliases_to_same_doc_all_repaired_when_target_replaced", func(t *testing.T) {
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
		if err := os.WriteFile(otherPath, []byte("---\nid: 99\nentity: experiments\nprofile: test\n---\n\nother\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: MultiAlias\n---\n\nSee [first](./other.md) and [second](other.md).\n\nTail text.\n")
		api := newWriteFakeAPI()
		api.entities["experiments/99"] = map[string]any{"body": "<p>other</p>", "content_type": 1, "title": "Other"}
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.WriteFile(otherPath, []byte("plain replacement secret\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "Tail text.", "Tail edited.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		pulled := mustRead(t, docPath)
		if strings.Contains(pulled, "other.md") {
			t.Fatalf("expected both ./other.md and other.md aliases repaired to entity URL, got:\n%s", pulled)
		}
		updated := strings.Replace(pulled, "Tail edited.", "Tail local.", 1)
		if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		api.attempted = nil
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("second Push: %v", err)
		}
		if len(api.attempted) != 0 {
			t.Fatalf("plain replacement other.md must never be uploaded, attempted=%v", api.attempted)
		}
	})

	t.Run("root_relative_download_url_schedules_placement_for_deleted_nested_fig", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figsDir := filepath.Join(dir, "figs")
		if err := os.MkdirAll(figsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedFig := filepath.Join(figsDir, "fig.png")
		if err := os.WriteFile(nestedFig, []byte("root-rel-png"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: RootRel\n---\n\n![chart](figs/fig.png)\n\nTail text.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(nestedFig); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		rootRelBody := strings.ReplaceAll(curBody, "https://e.example/app/download.php?", "/app/download.php?")
		rootRelBody = strings.Replace(rootRelBody, "Tail text.", "Tail edited.", 1)
		api.entities["experiments/42"]["body"] = rootRelBody
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "fig.png")); err != nil {
			t.Fatalf("expected root-relative /app/download.php upload downloaded to docDir/fig.png: %v", err)
		}
		pulled := mustRead(t, docPath)
		if !strings.Contains(pulled, "![chart](fig.png)") {
			t.Fatalf("expected preserved block updated to placed fig.png, got:\n%s", pulled)
		}
	})

	t.Run("retired_attachment_mapping_never_rewrites_remote_linked_path_to_local_file", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figsDir := filepath.Join(dir, "figs")
		if err := os.MkdirAll(figsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedFig := filepath.Join(figsDir, "fig.png")
		if err := os.WriteFile(nestedFig, []byte("original-fig"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: RetiredMap\n---\n\n![chart](figs/fig.png)\n\nTail text.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(nestedFig); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("unrelated-secret-root-fig"), 0o644); err != nil {
			t.Fatal(err)
		}
		api.entities["experiments/42"]["body"] = `<p><img src="figs/fig.png"></p><p>Tail text.</p>`
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("first Pull: %v", err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("second unchanged Pull: %v", err)
		}
		pulled := mustRead(t, docPath)
		if !strings.Contains(pulled, "figs/fig.png") {
			t.Fatalf("retired attachment mapping overwrote remote-linked figs/fig.png:\n%s", pulled)
		}
		updated := strings.Replace(pulled, "Tail text.", "Tail local.", 1)
		if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		api.attempted = nil
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push after pulls: %v", err)
		}
		if len(api.attempted) != 0 {
			t.Fatalf("unrelated root fig.png must never be uploaded, attempted=%v", api.attempted)
		}
	})

	t.Run("literal_backticks_around_html_anchor_do_not_hide_active_entity_target", func(t *testing.T) {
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
		if err := os.WriteFile(otherPath, []byte("---\nid: 99\nentity: experiments\nprofile: test\n---\n\nother\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: BacktickHTML\n---\n\n<p>&#96;<a href=\"other.md\">other</a>&#96;</p>\n\nTail text.\n")
		api := newWriteFakeAPI()
		api.entities["experiments/99"] = map[string]any{"body": "<p>other</p>", "content_type": 1, "title": "Other"}
		api.patchTransform = func(doc map[string]any) map[string]any {
			if b, ok := doc["body"].(string); ok {
				doc["body"] = strings.ReplaceAll(b, "&#96;", "`")
			}
			return doc
		}
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		api.patchTransform = nil
		if err := os.WriteFile(otherPath, []byte("plain replacement secret\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "Tail text.", "Tail edited.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		pulled := mustRead(t, docPath)
		if strings.Contains(pulled, "other.md") {
			t.Fatalf("stale doc link inside literal backticks must be repaired to entity URL, got:\n%s", pulled)
		}
		updated := strings.Replace(pulled, "Tail edited.", "Tail local.", 1)
		if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		api.attempted = nil
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("second Push: %v", err)
		}
		if len(api.attempted) != 0 {
			t.Fatalf("plain replacement other.md must never be uploaded, attempted=%v", api.attempted)
		}
	})

	t.Run("active_attachment_keeps_server_url_when_basename_reserved_by_remote_linked_path", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figsDir := filepath.Join(dir, "figs")
		if err := os.MkdirAll(figsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedFig := filepath.Join(figsDir, "fig.png")
		if err := os.WriteFile(nestedFig, []byte("nested-fig-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: ReservedBase\n---\n\n![chart](figs/fig.png)\n\nTail text.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(nestedFig); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "<p>Tail text.</p>", `<p><img src="fig.png"></p><p>Tail edited.</p>`, 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		pulled := mustRead(t, docPath)
		if !strings.Contains(pulled, "![chart](https://e.example/app/download.php?") {
			t.Fatalf("expected active attachment to keep server URL when fig.png is reserved, got:\n%s", pulled)
		}
		updated := strings.Replace(pulled, "Tail edited.", "Tail local.", 1)
		if err := os.WriteFile(docPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("second Push: %v", err)
		}
		finalBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		if !strings.Contains(finalBody, "app/download.php?") {
			t.Fatalf("server attachment URL was lost on subsequent push:\n%s", finalBody)
		}
	})

	t.Run("partial_invalid_alias_in_edited_paragraph_does_not_trigger_false_lossy_conflict", func(t *testing.T) {
		home := setIsolatedHome(t)
		cfgDir := filepath.Join(home, ".config", "elport")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("default_profile = \"test\"\n\n[profiles.test]\nbase_url = \"https://e.example\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		subDir := filepath.Join(dir, "sub")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		validDoc := filepath.Join(dir, "valid99.md")
		staleDoc := filepath.Join(subDir, "stale99.md")
		doc99 := []byte("---\nid: 99\nentity: experiments\nprofile: test\n---\n\nother\n")
		if err := os.WriteFile(validDoc, doc99, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staleDoc, doc99, 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: PartialStale\n---\n\nKeep [v](valid99.md).\n\nEdit [s](sub/stale99.md) here.\n")
		api := newWriteFakeAPI()
		api.entities["experiments/99"] = map[string]any{"body": "<p>other</p>", "content_type": 1, "title": "Other"}
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(staleDoc); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, " here.", " updated.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("expected clean Pull without false lossy conflict, got: %v", err)
		}
		pulled := mustRead(t, docPath)
		if !strings.Contains(pulled, "[v](valid99.md)") || !strings.Contains(pulled, "updated.") {
			t.Fatalf("unexpected pulled body:\n%s", pulled)
		}
	})

	t.Run("case_folded_remote_linked_path_reserves_attachment_basename_and_survives_later_edits", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		figsDir := filepath.Join(dir, "figs")
		if err := os.MkdirAll(figsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedFig := filepath.Join(figsDir, "fig.png")
		if err := os.WriteFile(nestedFig, []byte("nested-fig-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: CaseFoldedReserve\n---\n\n![chart](figs/fig.png)\n\nTail text.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(nestedFig); err != nil {
			t.Fatal(err)
		}
		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, "<p>Tail text.</p>", `<p><img src="Fig.png"> Tail edited.</p>`, 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("first Pull: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "fig.png")); err == nil {
			t.Fatalf("attachment fig.png must not be placed at path reserved by case-folded Remote-linked Fig.png")
		}
		pulled1 := mustRead(t, docPath)
		if !strings.Contains(pulled1, "![chart](https://e.example/app/download.php?") || !strings.Contains(pulled1, "![](Fig.png)") {
			t.Fatalf("expected server URL for attachment and bare Fig.png preserved, got:\n%s", pulled1)
		}

		api.entities["experiments/42"]["body"] = strings.Replace(
			fmt.Sprint(api.entities["experiments/42"]["body"]),
			`<p><img src="Fig.png"> Tail edited.</p>`,
			`<p><img src="fig.png"> Tail edited twice.</p>`,
			1,
		)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("subsequent Pull after editing bare reference paragraph failed: %v", err)
		}
		pulled2 := mustRead(t, docPath)
		if !strings.Contains(pulled2, "![](fig.png) Tail edited twice.") {
			t.Fatalf("unexpected body after editing bare reference paragraph:\n%s", pulled2)
		}

		api.entities["experiments/42"]["body"] = strings.Replace(
			fmt.Sprint(api.entities["experiments/42"]["body"]),
			"Tail edited twice.",
			"Tail edited thrice.",
			1,
		)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("third Pull after S8 pull raised false lossy conflict: %v", err)
		}
		pulled3 := mustRead(t, docPath)
		if !strings.Contains(pulled3, "![](fig.png) Tail edited thrice.") {
			t.Fatalf("unexpected body after third Pull:\n%s", pulled3)
		}
	})

	t.Run("same_paragraph_bare_and_attachment_references_survive_unchanged_second_pull", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		rootFig := filepath.Join(dir, "fig.png")
		if err := os.WriteFile(rootFig, []byte("root-fig-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: SamePara\n---\n\n![chart](fig.png)\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		pushedBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(pushedBody, "<p>", `<p><img src="fig.png"> `, 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("first Pull: %v", err)
		}
		pulled1 := mustRead(t, docPath)
		if !strings.Contains(pulled1, "![](fig.png)") || !strings.Contains(pulled1, "![chart](https://e.example/app/download.php?") {
			t.Fatalf("expected both bare fig.png and server attachment URL after first Pull, got:\n%s", pulled1)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("unchanged second Pull: %v", err)
		}
		pulled2 := mustRead(t, docPath)
		if pulled2 != pulled1 {
			t.Fatalf("unchanged second Pull mutated bare remote-linked reference:\nbefore:\n%s\nafter:\n%s", pulled1, pulled2)
		}
	})

	t.Run("explicit_attachments_waiver_keeps_localized_basename_across_web_edits", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "fig.png"), []byte("waived-fig-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := filepath.Join(dir, "report.md")
		if err := os.WriteFile(docPath, []byte("---\nid: 42\nentity: experiments\nprofile: test\ntitle: Waiver\nattachments:\n  - fig.png\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		api := newWriteFakeAPI()
		api.patchTransform = func(doc map[string]any) map[string]any {
			if b, ok := doc["body"].(string); ok {
				doc["body"] = strings.ReplaceAll(b, `alt="Custom caption"`, `alt="fig.png"`)
			}
			return doc
		}
		api.entities["experiments/42"] = map[string]any{
			"id":           42,
			"title":        "Waiver",
			"body":         `<p><img src="fig.png"></p><p>Tail text.</p>`,
			"content_type": 1,
		}
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("initial Pull: %v", err)
		}
		editedLocal := strings.Replace(mustRead(t, docPath), "![](fig.png)", "__Bold__ ![Custom caption](fig.png)", 1)
		if err := os.WriteFile(docPath, []byte(editedLocal), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push with explicit attachments: %v", err)
		}
		pushed := fmt.Sprint(api.entities["experiments/42"]["body"])
		if !strings.Contains(pushed, "app/download.php?") {
			t.Fatalf("expected explicit attachments fig.png uploaded and linked, got:\n%s", pushed)
		}
		api.entities["experiments/42"]["body"] = strings.Replace(pushed, "Tail text.", "Tail edited.", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull after Web edit: %v", err)
		}
		pulled := mustRead(t, docPath)
		if !strings.Contains(pulled, "__Bold__ ![Custom caption](fig.png)") || strings.Contains(pulled, "app/download.php?") {
			t.Fatalf("expected explicit attachments waiver to preserve raw __Bold__ and custom alt, got:\n%s", pulled)
		}
	})

	t.Run("deleted_attachment_restores_without_false_lossy_conflict_when_server_overwrote_alt_or_other_refs_broken", func(t *testing.T) {
		home := setIsolatedHome(t)
		cfgDir := filepath.Join(home, ".config", "elport")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("default_profile = \"test\"\n\n[profiles.test]\nbase_url = \"https://e.example\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		figPath := filepath.Join(dir, "fig.png")
		dataPath := filepath.Join(dir, "data.csv")
		escDocPath := filepath.Join(dir, "my_other.md")
		if err := os.WriteFile(figPath, []byte("fig-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dataPath, []byte("a,b\n1,2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(escDocPath, []byte("---\nid: 99\nentity: experiments\nprofile: test\n---\n\nother\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := setupHTMLDoc(t, dir, "---\ntitle: RestoreAlt\nattachments:\n  - data.csv\n---\n\n__Bold__ ![My custom chart](fig.png)\n\nSee [doc](my\\_other.md) here.\n")
		api := newWriteFakeAPI()
		api.entities["experiments/99"] = map[string]any{"body": "<p>other</p>", "content_type": 1, "title": "Other"}
		api.patchTransform = func(doc map[string]any) map[string]any {
			if b, ok := doc["body"].(string); ok {
				doc["body"] = strings.ReplaceAll(b, `alt="My custom chart"`, `alt="fig.png"`)
			}
			return doc
		}
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.Remove(figPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(dataPath); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("unchanged Pull after deleting fig.png and data.csv failed: %v", err)
		}
		if _, err := os.Stat(figPath); err != nil {
			t.Fatalf("expected fig.png restored: %v", err)
		}
		if !strings.Contains(mustRead(t, docPath), "__Bold__ ![My custom chart](fig.png)") {
			t.Fatalf("expected raw formatting and custom alt preserved, got:\n%s", mustRead(t, docPath))
		}

		curBody := fmt.Sprint(api.entities["experiments/42"]["body"])
		api.entities["experiments/42"]["body"] = strings.Replace(curBody, " here.", " updated. <!-- inline -->", 1)
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull after Web edit to escaped doc link paragraph failed: %v", err)
		}
		pulled2 := mustRead(t, docPath)
		if !strings.Contains(pulled2, "(my\\_other.md)") || !strings.Contains(pulled2, "updated.") {
			t.Fatalf("expected backslash-escaped doc link preserved and inline comment handled, got:\n%s", pulled2)
		}
	})

	t.Run("merge_resolved_after_editing_sidecar_keeps_bases_consistent_and_pushes_edit", func(t *testing.T) {
		setIsolatedHome(t)
		dir := t.TempDir()
		docPath := setupHTMLDoc(t, dir, "---\ntitle: MergeSidecar\n---\n\nFirst.\n\nMid.\n")
		api := newWriteFakeAPI()
		cfg := testConfig()
		var out, errBuf bytes.Buffer
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("initial Push: %v", err)
		}
		if err := os.WriteFile(docPath, []byte(strings.Replace(mustRead(t, docPath), "First.", "First local.", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		api.entities["experiments/42"]["body"] = "<p>First remote.</p><p>Mid.</p>"
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err == nil {
			t.Fatalf("expected conflict on Pull")
		}
		sidecar := sync.SidecarPath(docPath)
		editedSidecar := strings.Replace(mustRead(t, sidecar), "Mid.", "Mid SIDE.", 1)
		if err := os.WriteFile(sidecar, []byte(editedSidecar), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(docPath, []byte(editedSidecar), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := sync.Merge(context.Background(), docPath, cfg, "", true, &out); err != nil {
			t.Fatalf("Merge --resolved: %v", err)
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Pull(context.Background(), docPath, api, cfg, "", &out, &errBuf); err != nil {
			t.Fatalf("Pull after Merge --resolved: %v", err)
		}
		if !strings.Contains(mustRead(t, docPath), "Mid SIDE.") {
			t.Fatalf("local edit after Merge --resolved was silently reverted:\n%s", mustRead(t, docPath))
		}
		out.Reset()
		errBuf.Reset()
		if _, err := sync.Push(context.Background(), docPath, api, cfg, sync.PushOptions{WorkDir: dir}, &out, &errBuf); err != nil {
			t.Fatalf("Push after Merge --resolved: %v", err)
		}
		if !strings.Contains(fmt.Sprint(api.entities["experiments/42"]["body"]), "Mid SIDE.") {
			t.Fatalf("Push after Merge --resolved failed to send edited body:\n%v", api.entities["experiments/42"]["body"])
		}
	})
}
