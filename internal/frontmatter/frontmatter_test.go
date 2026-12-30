package frontmatter_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/youthesame/elport/internal/frontmatter"
)

type fmFixture struct {
	Parse []struct {
		Name     string         `json:"name"`
		Input    string         `json:"input"`
		Meta     map[string]any `json:"meta"`
		KeyOrder []string       `json:"key_order"`
		Body     string         `json:"body"`
		Error    string         `json:"error"`
	} `json:"parse"`
	Render []struct {
		Name     string         `json:"name"`
		Meta     map[string]any `json:"meta"`
		KeyOrder []string       `json:"key_order"`
		Body     string         `json:"body"`
		Output   string         `json:"output"`
	} `json:"render"`
	TextMeta []struct {
		Name  string         `json:"name"`
		Input string         `json:"input"`
		Meta  map[string]any `json:"meta"`
	} `json:"text_meta"`
	ParseServerID []struct {
		Name  string `json:"name"`
		Input any    `json:"input"`
		ID    int    `json:"id"`
		Error string `json:"error"`
	} `json:"parse_server_id"`
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case float64:
		if float64(int(x)) == x {
			return int(x)
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeJSONNumbers(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeJSONNumbers(val)
		}
		return out
	case []string:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = val
		}
		return out
	default:
		return v
	}
}

func loadFixture(t *testing.T) fmFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "frontmatter.json"))
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var fx fmFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("unmarshal golden fixture: %v", err)
	}
	return fx
}

func TestFrontmatterGoldenParse(t *testing.T) {
	fx := loadFixture(t)
	for _, tc := range fx.Parse {
		t.Run(tc.Name, func(t *testing.T) {
			meta, body, err := frontmatter.Parse(tc.Input)
			if tc.Error != "" {
				if err == nil {
					t.Fatalf("expected error %q, got meta=%v body=%q", tc.Error, meta.Values, body)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if body != tc.Body {
				t.Errorf("body = %q, want %q", body, tc.Body)
			}
			if !slices.Equal(meta.Order, tc.KeyOrder) {
				t.Errorf("key_order = %v, want %v", meta.Order, tc.KeyOrder)
			}
			gotMeta := normalizeJSONNumbers(meta.Values)
			wantMeta := normalizeJSONNumbers(tc.Meta)
			if !reflect.DeepEqual(gotMeta, wantMeta) {
				t.Errorf("meta = %#v, want %#v", gotMeta, wantMeta)
			}
		})
	}
}

func TestFrontmatterGoldenRender(t *testing.T) {
	fx := loadFixture(t)
	for _, tc := range fx.Render {
		t.Run(tc.Name, func(t *testing.T) {
			meta := frontmatter.NewMeta()
			for _, k := range tc.KeyOrder {
				meta.Set(k, normalizeJSONNumbers(tc.Meta[k]))
			}
			got := frontmatter.Render(meta, tc.Body)
			if got != tc.Output {
				t.Errorf("Render mismatch:\ngot:\n%q\nwant:\n%q", got, tc.Output)
			}
		})
	}
}

func TestFrontmatterGoldenTextMeta(t *testing.T) {
	fx := loadFixture(t)
	for _, tc := range fx.TextMeta {
		t.Run(tc.Name, func(t *testing.T) {
			got, ok := frontmatter.TextMeta(tc.Input)
			if tc.Meta == nil {
				if ok {
					t.Fatalf("expected nil meta, got %#v", got.Values)
				}
				return
			}
			if !ok {
				t.Fatalf("expected meta %#v, got ok=false", tc.Meta)
			}
			if !reflect.DeepEqual(normalizeJSONNumbers(got.Values), normalizeJSONNumbers(tc.Meta)) {
				t.Errorf("meta = %#v, want %#v", got.Values, tc.Meta)
			}
		})
	}
}

func TestFrontmatterGoldenParseServerID(t *testing.T) {
	fx := loadFixture(t)
	for _, tc := range fx.ParseServerID {
		t.Run(tc.Name, func(t *testing.T) {
			input := normalizeJSONNumbers(tc.Input)
			got, err := frontmatter.ParseServerID(input)
			if tc.Error != "" {
				if err == nil {
					t.Fatalf("expected error %q, got %d", tc.Error, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.ID {
				t.Errorf("got %d, want %d", got, tc.ID)
			}
		})
	}
}

func TestFrontmatterRenderParseRoundTripRapid(t *testing.T) {

	hostile := []rune{'\n', '\t', '\r', 0, 0x7f, 0x85, 0x9f, 0xa0, 0x2028, 0x2029, 0xfeff, 0xfffe, 0xffff, ':', '-', '#', ' ', '\'', '"', '\\', '日'}
	remoteText := rapid.StringOf(rapid.OneOf(rapid.SampledFrom(hostile), rapid.Rune()))
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.IntRange(1, 100000).Draw(t, "id")
		title := rapid.OneOf(rapid.StringMatching(`[A-Za-z0-9 _:#'"\n\t\x00日本語]{1,30}`), remoteText).Draw(t, "title")
		category := remoteText.Draw(t, "category")
		tags := rapid.SliceOfN(remoteText, 1, 4).Draw(t, "tags")
		profile := rapid.StringMatching(`[A-Za-z0-9_-]{1,12}`).Draw(t, "profile")
		body := rapid.StringMatching(`[\nA-Za-z0-9 日本語._-]{0,40}`).Draw(t, "body")

		meta := frontmatter.NewMeta()
		meta.Set("id", id)
		meta.Set("profile", profile)
		meta.Set("title", title)
		meta.Set("category", category)
		meta.Set("tags", tags)

		rendered := frontmatter.Render(meta, body)
		parsed, parsedBody, err := frontmatter.Parse(rendered)
		if err != nil {
			t.Fatalf("Parse(Render(...)) failed: %v\nrendered=%q", err, rendered)
		}
		if parsedBody != body {
			t.Fatalf("body mismatch: got %q, want %q", parsedBody, body)
		}
		if !reflect.DeepEqual(parsed.Order, meta.Order) {
			t.Fatalf("remote text changed the key set: got %q, want %q\nrendered=%q", parsed.Order, meta.Order, rendered)
		}
		wantTags := make([]any, len(tags))
		for i, tag := range tags {
			wantTags[i] = tag
		}
		if parsed.Values["id"] != id || parsed.Values["profile"] != profile || parsed.Values["title"] != title ||
			parsed.Values["category"] != category || !reflect.DeepEqual(parsed.Values["tags"], wantTags) {
			t.Fatalf("meta mismatch: got %#v, want id=%d profile=%q title=%q category=%q tags=%q", parsed.Values, id, profile, title, category, tags)
		}
	})
}

func TestFrontmatterYAML12EdgeCasesAndUTF8Validation(t *testing.T) {
	meta, _, err := frontmatter.Parse("---\nid: 017\n---\nBody\n")
	if err != nil {
		t.Fatalf("id: 017 failed: %v", err)
	}
	if meta.Values["id"] != 17 {
		t.Errorf("id: 017 = %#v, want 17", meta.Values["id"])
	}
	meta, _, err = frontmatter.Parse("---\nid: !!int 017\n---\nBody\n")
	if err != nil {
		t.Fatalf("id: !!int 017 failed: %v", err)
	}
	if meta.Values["id"] != 17 {
		t.Errorf("id: !!int 017 = %#v, want 17", meta.Values["id"])
	}
	meta, _, err = frontmatter.Parse("---\ntitle: true\nprofile: false\ntags: [y, n, yes, no, on, off, 017, 0o17, 08, 0x10, 0b101, 1_000, true, false, ~]\n---\nBody\n")
	if err != nil {
		t.Fatalf("yaml 1.2 scalars failed: %v", err)
	}
	if meta.Values["title"] != "true" || meta.Values["profile"] != "false" {
		t.Errorf("title/profile = (%#v, %#v), want (\"true\", \"false\")", meta.Values["title"], meta.Values["profile"])
	}
	wantTags := []any{"y", "n", "yes", "no", "on", "off", 17, 15, 8, 16, 5, 1000, true, false, nil}
	if !reflect.DeepEqual(meta.Values["tags"], wantTags) {
		t.Errorf("tags = %#v, want %#v", meta.Values["tags"], wantTags)
	}
	meta, _, err = frontmatter.Parse("---\ntitle: 5.0\nprofile: 1.0\n---\nBody\n")
	if err != nil {
		t.Fatalf("title: 5.0 / profile: 1.0 failed: %v", err)
	}
	if meta.Values["title"] != "5.0" || meta.Values["profile"] != "1.0" {
		t.Errorf("title/profile = (%#v, %#v), want (\"5.0\", \"1.0\")", meta.Values["title"], meta.Values["profile"])
	}
	meta, _, err = frontmatter.Parse("---\ntitle: 08\n---\nBody\n")
	if err != nil {
		t.Fatalf("title: 08 failed: %v", err)
	}
	if meta.Values["title"] != "08" {
		t.Errorf("title: 08 = %#v, want \"08\"", meta.Values["title"])
	}
	meta, _, err = frontmatter.Parse("---\ntitle: 1234567.0\n---\nBody\n")
	if err != nil {
		t.Fatalf("title: 1234567.0 failed: %v", err)
	}
	if meta.Values["title"] != "1234567.0" {
		t.Errorf("title: 1234567.0 = %#v, want \"1234567.0\"", meta.Values["title"])
	}
	if _, _, err := frontmatter.Parse("---\ntitle: [a]\n---\nBody\n"); err == nil {
		t.Error("expected non-scalar title to be rejected")
	}
	if _, _, err := frontmatter.Parse("---\ntitle: !!binary ZGF0YQ==\n---\nBody\n"); err == nil {
		t.Error("expected !!binary title to be rejected")
	}
	meta, _, err = frontmatter.Parse("---\nattachments: '08'\n---\nBody\n")
	if err != nil {
		t.Fatalf("attachments: '08' failed: %v", err)
	}
	if !reflect.DeepEqual(meta.Values["attachments"], []string{"08"}) {
		t.Errorf("attachments: '08' = %#v, want [\"08\"]", meta.Values["attachments"])
	}
	meta, _, err = frontmatter.Parse("---\nattachments: 08\n---\nBody\n")
	if err != nil {
		t.Fatalf("attachments: 08 failed: %v", err)
	}
	if !reflect.DeepEqual(meta.Values["attachments"], []string{"08"}) {
		t.Errorf("attachments: 08 = %#v, want [\"08\"]", meta.Values["attachments"])
	}
	if _, _, err := frontmatter.Parse("---\nattachments: 5.0\n---\nBody\n"); err == nil {
		t.Error("expected float in attachments to be rejected")
	}
	if _, _, err := frontmatter.Parse("---\nattachments: !!binary ZGF0YS5jc3Y=\n---\nBody\n"); err == nil {
		t.Error("expected !!binary in attachments to be rejected")
	}
	if _, _, err := frontmatter.Parse("---\ntrue: 1\n1: 2\n---\nBody\n"); err == nil || !strings.Contains(err.Error(), "unknown front matter key") {
		t.Errorf("expected true and 1 to be distinct unknown keys, got %v", err)
	}
	if _, _, err := frontmatter.Parse("---\ntrue: 1\n'true': 2\n---\nBody\n"); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Errorf("expected duplicate key between true and 'true', got %v", err)
	}
	if _, _, err := frontmatter.Parse("---\nnull: 1\n~: 2\n---\nBody\n"); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Errorf("expected duplicate key between null and ~, got %v", err)
	}
	if _, _, err := frontmatter.Parse("---\n[1, 2]: x\n---\nBody\n"); err == nil || !strings.Contains(err.Error(), "unhashable key") {
		t.Errorf("expected unhashable sequence key to be rejected, got %v", err)
	}
	setDoc := "---\n!!set {a: null}\n---\nBody\n"
	m, b, err := frontmatter.Parse(setDoc)
	if err != nil || m.Len() != 0 || b != setDoc {
		t.Errorf("top-level !!set = (%v, %q, %v), want empty meta and full body", m.Values, b, err)
	}
	if _, _, err := frontmatter.Parse("---\ntags: !!set {a: null}\n---\nBody\n"); err == nil {
		t.Error("expected tags: !!set to be rejected")
	}

	dir := t.TempDir()
	badUTF8 := filepath.Join(dir, "bad.md")
	if err := os.WriteFile(badUTF8, []byte("---\nid: 5\nprofile: lab\n---\n\xff\xfe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := frontmatter.DocumentMeta(badUTF8); ok {
		t.Error("DocumentMeta must reject files with invalid UTF-8 bytes in body")
	}
	if _, ok := frontmatter.ReadFileMeta(badUTF8); ok {
		t.Error("ReadFileMeta must reject files with invalid UTF-8 bytes in body")
	}
	draftPath := filepath.Join(dir, "draft.md")
	if err := os.WriteFile(draftPath, []byte("---\r\ntitle: Draft\r\n---\r\nbody\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m, ok := frontmatter.ReadFileMeta(draftPath); !ok || m.Values["title"] != "Draft" {
		t.Errorf("ReadFileMeta(draft) = (%v, %v), want title=Draft", m.Values, ok)
	}
	if _, ok := frontmatter.DocumentMeta(draftPath); ok {
		t.Error("DocumentMeta must reject documents without id/profile")
	}
	plainPath := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(plainPath, []byte("no front matter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := frontmatter.ReadFileMeta(plainPath); ok {
		t.Error("ReadFileMeta must reject files without opener")
	}

	for _, val := range []string{"0E0_", "1_0.5", "017", "08", "0o17", "0x10", "0b101", "yes", "no", "on", "off", ".inf", ".nan"} {
		meta := frontmatter.NewMeta()
		meta.Set("id", 1)
		meta.Set("profile", val)
		meta.Set("tags", []string{val})
		rendered := frontmatter.Render(meta, "")
		parsed, _, err := frontmatter.Parse(rendered)
		if err != nil {
			t.Fatalf("Parse(Render(%q)) failed: %v\nrendered=%q", val, err, rendered)
		}
		if parsed.Values["profile"] != val {
			t.Errorf("profile round-trip for %q = %#v (rendered=%q)", val, parsed.Values["profile"], rendered)
		}
		if !reflect.DeepEqual(parsed.Values["tags"], []any{val}) {
			t.Errorf("tags round-trip for %q = %#v (rendered=%q)", val, parsed.Values["tags"], rendered)
		}
	}
}

func TestFrontmatterFormatKey(t *testing.T) {

	for _, val := range []string{"markdown", "html"} {
		doc := "---\nid: 7\nformat: " + val + "\n---\nBody\n"
		meta, body, err := frontmatter.Parse(doc)
		if err != nil {
			t.Fatalf("Parse format=%s failed: %v", val, err)
		}
		if meta.Values["format"] != val {
			t.Errorf("format = %#v, want %q", meta.Values["format"], val)
		}
		if body != "Body\n" {
			t.Errorf("body = %q, want %q", body, "Body\n")
		}
		rendered := frontmatter.Render(meta, body)
		reparsed, _, err := frontmatter.Parse(rendered)
		if err != nil {
			t.Fatalf("reparse rendered format=%s failed: %v", val, err)
		}
		if reparsed.Values["format"] != val {
			t.Errorf("reparsed format = %#v, want %q", reparsed.Values["format"], val)
		}
	}

	for _, bad := range []string{"HTML", "md", "1", "true", "null", "[html]"} {
		doc := "---\nformat: " + bad + "\n---\nBody\n"
		if _, _, err := frontmatter.Parse(doc); err == nil {
			t.Errorf("expected format: %s to be rejected", bad)
		}
	}
}

func TestFrontmatterDateKey(t *testing.T) {
	validCases := []struct {
		raw  string
		want string
	}{
		{"2026-08-15", "2026-08-15"},
		{`"2026-08-15"`, "2026-08-15"},
		{"'2026-08-15'", "2026-08-15"},
		{"2024-02-29", "2024-02-29"},
		{"1000-01-01", "1000-01-01"},
	}
	for _, tc := range validCases {
		doc := "---\nid: 7\ndate: " + tc.raw + "\n---\nBody\n"
		meta, body, err := frontmatter.Parse(doc)
		if err != nil {
			t.Fatalf("Parse date=%s failed: %v", tc.raw, err)
		}
		if meta.Values["date"] != tc.want {
			t.Errorf("date(%s) = %#v, want %q", tc.raw, meta.Values["date"], tc.want)
		}
		if body != "Body\n" {
			t.Errorf("body = %q, want %q", body, "Body\n")
		}
		rendered := frontmatter.Render(meta, body)
		reparsed, _, err := frontmatter.Parse(rendered)
		if err != nil {
			t.Fatalf("reparse rendered date=%s failed: %v\nrendered=%q", tc.raw, err, rendered)
		}
		if reparsed.Values["date"] != tc.want {
			t.Errorf("reparsed date(%s) = %#v, want %q", tc.raw, reparsed.Values["date"], tc.want)
		}
	}

	invalidYAML := []string{
		"",
		"null",
		"~",
		`""`,
		"20260815",
		"true",
		"[2026-08-15]",
		"{y: 2026}",
		`"0000-01-01"`,
		`"0999-12-31"`,
		`"2026-8-5"`,
		`"2026/08/15"`,
		`"2026-02-30"`,
		`"2026-02-29"`,
		`"2026-08-15 14:30:00"`,
		`"2026-08-15T00:00:00Z"`,
		`" 2026-08-15 "`,
		"not-a-date",
	}
	for _, bad := range invalidYAML {
		doc := "---\ndate: " + bad + "\n---\nBody\n"
		if _, _, err := frontmatter.Parse(doc); err == nil {
			t.Errorf("expected date: %s to be rejected", bad)
		}
	}

	if got, err := frontmatter.ValidateDate("2026-08-15"); err != nil || got != "2026-08-15" {
		t.Errorf("ValidateDate(2026-08-15) = (%q, %v), want (\"2026-08-15\", nil)", got, err)
	}
	for _, bad := range []any{nil, "", 20260815, true, []string{"2026-08-15"}, map[string]any{"d": "2026-08-15"}, "2026-02-30"} {
		if _, err := frontmatter.ValidateDate(bad); err == nil {
			t.Errorf("ValidateDate(%#v) succeeded, want error", bad)
		}
	}
}

func TestFrontmatterRawBodyPreservesCRLF(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "crlf frontmatter and body with blank separator",
			in:   "---\r\nid: 42\r\nformat: html\r\n---\r\n\r\nLine 1\r\nLine 2\r\n",
			want: "Line 1\r\nLine 2\r\n",
		},
		{
			name: "utf8 bom with crlf body and no blank separator",
			in:   "\ufeff---\r\nid: 42\r\n---\r\nLine 1\r\nLine 2",
			want: "Line 1\r\nLine 2",
		},
		{
			name: "extra blank line preserved",
			in:   "---\r\nid: 42\r\n---\r\n\r\n\r\nBody\r\n",
			want: "\r\nBody\r\n",
		},
		{
			name: "lone cr delimiters preserved",
			in:   "---\rid: 42\r---\r\rBody\r",
			want: "Body\r",
		},
		{
			name: "no frontmatter returns original",
			in:   "Plain\r\nBody\r\n",
			want: "Plain\r\nBody\r\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := frontmatter.RawBody(tc.in); got != tc.want {
				t.Errorf("RawBody(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
