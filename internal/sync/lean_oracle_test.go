package sync_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
	"github.com/youthesame/elport/internal/render"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/sync"
	"github.com/youthesame/elport/internal/transclude"
)

type leanDoc struct {
	Body    string   `json:"body"`
	Format  string   `json:"format"`
	HasID   bool     `json:"hasId"`
	Listed  bool     `json:"listed"`
	MetaRev int      `json:"metaRev"`
	Order   []string `json:"order"`
}

type leanSaved struct {
	HasBase          bool    `json:"hasBase"`
	LocalBase        string  `json:"localBase"`
	RemoteBase       string  `json:"remoteBase"`
	ContentType      int     `json:"contentType"`
	MetaRev          int     `json:"metaRev"`
	PendingCreate    bool    `json:"pendingCreate"`
	BodySent         bool    `json:"bodySent"`
	PendingBody      *string `json:"pendingBody"`
	PendingBodyCT    int     `json:"pendingBodyCT"`
	PendingRemote    *string `json:"pendingRemote"`
	PendingRemoteCT  int     `json:"pendingRemoteCT"`
	RememberedSecret bool    `json:"rememberedSecret"`
	AttFig           bool    `json:"attFig"`
	AttSecret        bool    `json:"attSecret"`
	DocLinks         string  `json:"docLinks"`
}

type leanRemote struct {
	Present bool   `json:"present"`
	Body    string `json:"body"`
	Locked  bool   `json:"locked"`
	IsHTML  bool   `json:"isHtml"`
	MetaRev int    `json:"metaRev"`
	Fig     bool   `json:"fig"`
	Secret  bool   `json:"secret"`
}

type leanSidecarMeta struct {
	Format  string   `json:"format"`
	Listed  bool     `json:"listed"`
	MetaRev int      `json:"metaRev"`
	Order   []string `json:"order"`
}

type leanSidecar struct {
	Body string           `json:"body"`
	Meta *leanSidecarMeta `json:"meta"`
}

type leanState struct {
	Doc            leanDoc      `json:"doc"`
	PathTracked    bool         `json:"pathTracked"`
	Saved          leanSaved    `json:"saved"`
	Remote         leanRemote   `json:"remote"`
	RemoteSidecar  *leanSidecar `json:"remoteSidecar"`
	BaseSidecar    *leanSidecar `json:"baseSidecar"`
	SecretUploaded bool         `json:"secretUploaded"`
}

type leanStep struct {
	State   leanState         `json:"state"`
	Outcome string            `json:"outcome"`
	Effects []json.RawMessage `json:"effects"`
}

type leanTraceFile struct {
	Name   string            `json:"name"`
	State  json.RawMessage   `json:"state"`
	Events []json.RawMessage `json:"events"`
	Steps  json.RawMessage   `json:"steps"`
}

type leanFault struct {
	Kind   string
	Body   string
	IsHTML bool
	Locked bool
}

type leanEvent struct {
	Kind      string
	Body      string
	Format    string
	Flag      bool
	Force     bool
	AssumeYes bool
	Fault     leanFault
}

var leanEventArg = map[string]string{
	"localEdit":  "body",
	"setFormat":  "format",
	"setListed":  "listed",
	"webEdit":    "body",
	"webSetLock": "locked",
	"webSetHtml": "html",
}

func (ev leanEvent) encode() any {
	switch ev.Kind {
	case "localEdit", "webEdit":
		return map[string]any{ev.Kind: map[string]any{"body": ev.Body}}
	case "setFormat":
		return map[string]any{ev.Kind: map[string]any{"format": ev.Format}}
	case "setListed", "webSetLock", "webSetHtml":
		return map[string]any{ev.Kind: map[string]any{leanEventArg[ev.Kind]: ev.Flag}}
	case "push":
		var fault any = ev.Fault.Kind
		if ev.Fault.Kind == "concurrentEdit" {
			fault = map[string]any{"concurrentEdit": map[string]any{"body": ev.Fault.Body, "isHtml": ev.Fault.IsHTML, "locked": ev.Fault.Locked}}
		}
		return map[string]any{"push": map[string]any{"force": ev.Force, "assumeYes": ev.AssumeYes, "fault": fault}}
	default:
		return ev.Kind
	}
}

func decodeLeanEvent(raw json.RawMessage) (leanEvent, error) {
	var kind string
	if err := json.Unmarshal(raw, &kind); err == nil {
		return leanEvent{Kind: kind}, nil
	}
	var obj map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) != 1 {
		return leanEvent{}, fmt.Errorf("bad event %s", raw)
	}
	var ev leanEvent
	for k, args := range obj {
		ev.Kind = k
		var err error
		get := func(name string, dst any) {
			if err == nil {
				err = json.Unmarshal(args[name], dst)
			}
		}
		switch k {
		case "localEdit", "webEdit":
			get("body", &ev.Body)
		case "setFormat":
			get("format", &ev.Format)
		case "setListed", "webSetLock", "webSetHtml":
			get(leanEventArg[k], &ev.Flag)
		case "push":
			get("force", &ev.Force)
			get("assumeYes", &ev.AssumeYes)
			var fs string
			if json.Unmarshal(args["fault"], &fs) == nil {
				ev.Fault.Kind = fs
			} else {
				var fo map[string]struct {
					Body   string `json:"body"`
					IsHTML bool   `json:"isHtml"`
					Locked bool   `json:"locked"`
				}
				get("fault", &fo)
				for fk, fv := range fo {
					ev.Fault = leanFault{Kind: fk, Body: fv.Body, IsHTML: fv.IsHTML, Locked: fv.Locked}
				}
			}
		default:
			err = fmt.Errorf("unknown event %s", k)
		}
		if err != nil {
			return leanEvent{}, err
		}
	}
	return ev, nil
}

func normalizeLeanEffect(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawObj); err != nil {
		return "?" + string(raw)
	}
	if pRaw, ok := rawObj["patchEntity"]; ok {
		var p struct {
			ContentType int    `json:"contentType"`
			Body        string `json:"body"`
		}
		if err := json.Unmarshal(pRaw, &p); err == nil {
			return fmt.Sprintf("patchEntity:%d:%s", p.ContentType, p.Body)
		}
	}
	if cRaw, ok := rawObj["createEntity"]; ok {
		var c struct {
			ContentType int `json:"contentType"`
		}
		if err := json.Unmarshal(cRaw, &c); err == nil {
			return fmt.Sprintf("createEntity:%d", c.ContentType)
		}
	}
	return "?" + string(raw)
}

func normalizeLeanEffects(raws []json.RawMessage) []string {
	out := []string{}
	for _, r := range raws {
		out = append(out, normalizeLeanEffect(r))
	}
	return out
}

const (
	leanBase        = "https://e.example"
	leanWebHTML1    = "<p>web html 1</p>\n"
	leanWebHTML2    = "<p>web html 2</p>\n"
	leanWebMD1      = "web html 1\n"
	leanWebMD2      = "web html 2\n"
	leanBacktickSec = "<p>`<img src=\"secret.csv\">`</p>\n"
	leanBacktickMD  = "\\`![](secret.csv)\\`\n"
)

type leanTB interface {
	Helper()
	Fatalf(format string, args ...any)
}

type leanHarness struct {
	tb      leanTB
	root    string
	dir     string
	docPath string
	api     *writeFakeAPI
	curID   int
	homes   int
	history []string
}

func newLeanHarness(tb leanTB, root string) *leanHarness {
	tb.Helper()
	h := &leanHarness{tb: tb, root: root, dir: filepath.Join(root, "doc")}
	h.docPath = filepath.Join(h.dir, "report.md")
	h.newHome()
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		tb.Fatalf("mkdir: %v", err)
	}
	for name, content := range map[string]string{"fig.png": "fig-png-bytes", "secret.csv": "secret-csv-bytes"} {
		if err := os.WriteFile(filepath.Join(h.dir, name), []byte(content), 0o644); err != nil {
			tb.Fatalf("write %s: %v", name, err)
		}
	}
	h.api = newWriteFakeAPI()
	h.api.categories["experiments"] = []map[string]any{
		{"id": json.Number("1"), "title": "Cat1"},
		{"id": json.Number("2"), "title": "Cat2"},
	}
	m := frontmatter.NewMeta()
	m.Set("title", "Lean")
	h.writeDoc(m, h.concreteLocal("v1"))
	h.resetFaults()
	return h
}

func (h *leanHarness) newHome() {
	h.homes++
	home := filepath.Join(h.root, fmt.Sprintf("home%d", h.homes))
	if err := os.MkdirAll(home, 0o755); err != nil {
		h.tb.Fatalf("mkdir home: %v", err)
	}
	if err := os.Setenv("HOME", home); err != nil {
		h.tb.Fatalf("setenv: %v", err)
	}
	if err := os.Setenv("USERPROFILE", home); err != nil {
		h.tb.Fatalf("setenv: %v", err)
	}
}

func (h *leanHarness) curKey() string {
	return fmt.Sprintf("experiments/%d", h.curID)
}

func (h *leanHarness) entity() map[string]any {
	if h.curID == 0 {
		return nil
	}
	return h.api.entities[h.curKey()]
}

func (h *leanHarness) resetFaults() {
	h.api.failUploadOnce = false
	h.api.failPatchOnce = false
	h.api.failVerifyOnce = false
	h.api.failGetOnce = false
	h.api.onGet = nil
	h.api.getQueue = nil
	h.api.patchTransform = categoryTransform
}

func categoryTransform(doc map[string]any) map[string]any {
	if c, ok := doc["category"]; ok && c != nil {
		doc["category_title"] = fmt.Sprintf("Cat%v", c)
	}
	return doc
}

func (h *leanHarness) readDoc() (frontmatter.Meta, string) {
	raw, err := os.ReadFile(h.docPath)
	if err != nil {
		h.tb.Fatalf("read doc: %v", err)
	}
	meta, body, err := frontmatter.Parse(string(raw))
	if err != nil {
		h.tb.Fatalf("parse doc: %v", err)
	}
	return meta, body
}

func (h *leanHarness) writeDoc(meta frontmatter.Meta, body string) {
	if err := os.WriteFile(h.docPath, []byte(frontmatter.Render(meta, body)), 0o644); err != nil {
		h.tb.Fatalf("write doc: %v", err)
	}
}

func (h *leanHarness) uploadURL(key, name string) string {
	for _, u := range h.api.uploads[key] {
		if fmt.Sprint(u["real_name"]) == name {
			id, _ := strconv.Atoi(fmt.Sprint(u["id"]))
			return transclude.DownloadURL(leanBase, transclude.Upload{ID: id, RealName: name, LongName: fmt.Sprint(u["long_name"]), Storage: 1})
		}
	}
	return ""
}

func leanEmbedsFig(sym string) bool {
	switch sym {
	case "v1|norm", "v1|comment_norm", "v2|norm", "v3|norm", "link_secret|norm", "link_secret|norm_url",
		"v1|html", "v1|html_raw", "v1|html_comment", "v1|html_comment_raw",
		"v2|html", "v2|html_raw", "v3|html", "v3|html_raw",
		"link_secret|html", "link_secret|html_url", "link_secret|html_raw", "link_secret|html_raw_url":
		return true
	}
	return false
}

func (h *leanHarness) ensureFig(key string) {
	if h.api.entities[key] == nil || h.uploadURL(key, "fig.png") != "" {
		return
	}
	uid := h.api.nextUploadID
	h.api.nextUploadID++
	raw := []byte("fig-png-bytes")
	h.api.downloads[uid] = raw
	h.api.uploads[key] = append(h.api.uploads[key], map[string]any{
		"id":             json.Number(strconv.Itoa(uid)),
		"real_name":      "fig.png",
		"long_name":      fmt.Sprintf("ab/%d-fig.png", uid),
		"storage":        1,
		"hash_algorithm": "sha256",
		"hash":           sha256Extra(raw)["hash"],
	})
}

func (h *leanHarness) concreteLocal(sym string) string {
	switch sym {
	case "":
		return ""
	case "v1", "v2", "v3":
		return sym + " ![a](fig.png)\n"
	case "v1|comment":
		return "<!-- keep -->\nv1 ![a](fig.png)\n"
	case "link_secret":
		return "[s](secret.csv) ![a](fig.png)\n"
	case "web_1":
		return leanWebMD1
	case "web_2":
		return leanWebMD2
	case "bt_secret_md":
		return leanBacktickMD
	}
	h.tb.Fatalf("no concrete local body for %q", sym)
	return ""
}

func leanRender(md string) string {
	out, err := render.MarkdownToHTML(md)
	if err != nil {
		panic(err)
	}
	return out
}

func leanRawHTML(md string) string {
	return strings.ReplaceAll(leanRender(md), "&amp;", "&")
}

func (h *leanHarness) concreteRemote(key, sym string) (string, bool) {
	fig := h.uploadURL(key, "fig.png")
	sec := h.uploadURL(key, "secret.csv")
	md := func(s string) (string, bool) {
		switch s {
		case "v1", "v2", "v3":
			return s + " ![a](" + fig + ")\n", true
		case "v1|comment":
			return "<!-- keep -->\nv1 ![a](" + fig + ")\n", true
		case "link_secret":
			return "[s](secret.csv) ![a](" + fig + ")\n", true
		case "link_secret_url":
			return "[s](" + sec + ") ![a](" + fig + ")\n", sec != ""
		}
		return "", false
	}
	switch sym {
	case "":
		return "", true
	case "web_html_1":
		return leanWebHTML1, true
	case "web_html_2":
		return leanWebHTML2, true
	case "web_1":
		return leanWebMD1, true
	case "web_2":
		return leanWebMD2, true
	case "bt_html_secret":
		return leanBacktickSec, true
	case "bt_secret_md":
		return leanBacktickMD, true
	case "v1|comment_norm":
		return md("v1|comment")
	case "v1|html_comment":
		b, ok := md("v1|comment")
		return leanRender(b), ok
	case "v1|html_comment_raw":
		b, ok := md("v1|comment")
		return leanRawHTML(b), ok
	case "link_secret|norm_url":
		return md("link_secret_url")
	case "link_secret|html_url":
		b, ok := md("link_secret_url")
		return leanRender(b), ok
	case "link_secret|html_raw_url":
		b, ok := md("link_secret_url")
		return leanRawHTML(b), ok
	}
	if base, ok := strings.CutSuffix(sym, "|html_raw"); ok {
		b, ok := md(base)
		return leanRawHTML(b), ok
	}
	if base, ok := strings.CutSuffix(sym, "|norm"); ok {
		return md(base)
	}
	if base, ok := strings.CutSuffix(sym, "|html"); ok {
		b, ok := md(base)
		if !ok {
			return "", false
		}
		return leanRender(b), true
	}
	return "", false
}

func abstractLeanBody(text string) string {
	download := strings.Contains(text, "app/download.php?")
	raw := ""
	if strings.Contains(text, "&name=") {
		raw = "_raw"
	}
	switch {
	case text == "":
		return ""
	case text == leanWebHTML1:
		return "web_html_1"
	case text == leanWebHTML2:
		return "web_html_2"
	case text == leanWebMD1:
		return "web_1"
	case text == leanWebMD2:
		return "web_2"
	case text == leanBacktickSec || text == "<p>`<img src=\"secret.csv\" alt=\"\">`</p>\n":
		return "bt_html_secret"
	case text == leanBacktickMD:
		return "bt_secret_md"
	case strings.HasPrefix(text, "<!-- keep -->\n"):
		rest := strings.TrimPrefix(text, "<!-- keep -->\n")
		if strings.HasPrefix(rest, "<p>v1 <img") {
			return "v1|html_comment" + raw
		}
		if strings.HasPrefix(rest, "v1 ") {
			if download {
				return "v1|comment_norm"
			}
			return "v1|comment"
		}
	case strings.HasPrefix(text, "<p><a href="):
		if strings.Contains(text, `href="secret.csv"`) {
			return "link_secret|html" + raw
		}
		if strings.Contains(text, `src="fig.png"`) {
			return "link_secret|html_sec_url"
		}
		return "link_secret|html" + raw + "_url"
	case strings.HasPrefix(text, "[s](") || strings.HasPrefix(text, `\[s\](`) || strings.HasPrefix(text, "<p>[s](") || strings.HasPrefix(text, "<p>&#91;s]("):
		if strings.Contains(text, "(secret.csv)") {
			if download {
				return "link_secret|norm"
			}
			return "link_secret"
		}
		if strings.Contains(text, "(fig.png)") {
			return "link_secret|sec_url"
		}
		return "link_secret|norm_url"
	}
	for _, v := range []string{"v1", "v2", "v3"} {
		if strings.HasPrefix(text, "<p>"+v+" ![a]") || strings.HasPrefix(text, "<p>"+v+" !&#91;a]") {
			return v + "|norm"
		}
		if strings.HasPrefix(text, "<p>"+v+" <img") {
			return v + "|html" + raw
		}
		if strings.HasPrefix(text, v+" ") {
			if download {
				return v + "|norm"
			}
			return v
		}
	}
	return "?" + text
}

func catRev(v any) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(fmt.Sprint(v), "Cat"))
	return n
}

func (h *leanHarness) observeSidecar(path string) *leanSidecar {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return &leanSidecar{Body: abstractLeanBody(text)}
	}
	meta, body, err := frontmatter.Parse(text)
	if err != nil {
		h.tb.Fatalf("parse sidecar %s: %v", path, err)
	}
	return &leanSidecar{Body: abstractLeanBody(body), Meta: &leanSidecarMeta{Format: formatOf(meta), Listed: listedOf(meta), MetaRev: catRev(meta.Values["category"]), Order: meta.Order}}
}

func formatOf(meta frontmatter.Meta) string {
	if f := sync.DocFormat(meta); f != "" {
		return f
	}
	return "omitted"
}

func listedOf(meta frontmatter.Meta) bool {
	raw, _ := json.Marshal(meta.Values["attachments"])
	return strings.Contains(string(raw), "secret.csv")
}

func (h *leanHarness) observe() leanState {
	h.tb.Helper()
	meta, body := h.readDoc()
	var st leanState
	st.Doc = leanDoc{Body: abstractLeanBody(body), Format: formatOf(meta), HasID: meta.Has("id"), Listed: listedOf(meta), MetaRev: catRev(meta.Values["category"]), Order: meta.Order}
	entries, err := state.ListEntries()
	if err != nil {
		h.tb.Fatalf("list state: %v", err)
	}
	resolved := transclude.ResolveNonStrict(h.docPath)
	for _, e := range entries {
		if e.Path != "" && filepath.Clean(e.Path) == filepath.Clean(resolved) {
			st.PathTracked = true
		}
	}
	if h.curID > 0 {
		saved, err := state.Load(leanBase, "experiments", strconv.Itoa(h.curID))
		if err != nil {
			h.tb.Fatalf("state.Load: %v", err)
		}
		if saved != nil {
			sv := &st.Saved
			sv.HasBase = sync.HasBase(saved)
			sv.LocalBase = abstractLeanBody(fmt.Sprint(valueOr(saved["local_base"], "")))
			sv.RemoteBase = abstractLeanBody(fmt.Sprint(valueOr(saved["remote_base"], "")))
			sv.ContentType = sync.SavedContentType(saved)
			if mb, ok := saved["meta_base"].(map[string]any); ok {
				sv.MetaRev = catRev(mb["category"])
			}
			sv.PendingCreate = saved["pending_create"] == true
			sv.BodySent = saved["body_sent"] == true
			if pb, ok := saved["pending_body"]; ok {
				a := abstractLeanBody(fmt.Sprint(valueOr(pb, "")))
				sv.PendingBody = &a
			}
			if pbct, ok := saved["pending_body_ct"]; ok {
				sv.PendingBodyCT, _ = strconv.Atoi(fmt.Sprint(pbct))
			}
			if pr, ok := saved["pending_remote"]; ok {
				a := abstractLeanBody(fmt.Sprint(valueOr(pr, "")))
				sv.PendingRemote = &a
			}
			if prct, ok := saved["pending_remote_ct"]; ok {
				sv.PendingRemoteCT, _ = strconv.Atoi(fmt.Sprint(prct))
			}
			if paths, ok := saved["remote_paths"].([]any); ok {
				for _, p := range paths {
					if p == "secret.csv" {
						sv.RememberedSecret = true
					}
				}
			}
			sv.DocLinks = docLinksKey(saved["doc_links"])
			if urls, ok := saved["attachment_urls"].([]any); ok {
				for _, u := range urls {
					sv.AttFig = sv.AttFig || strings.Contains(fmt.Sprint(u), "fig.png")
					sv.AttSecret = sv.AttSecret || strings.Contains(fmt.Sprint(u), "secret.csv")
				}
			}
		}
	}
	if ent := h.entity(); ent != nil {
		st.Remote = leanRemote{
			Present: true,
			Body:    abstractLeanBody(fmt.Sprint(valueOr(ent["body"], ""))),
			Locked:  fmt.Sprint(ent["locked"]) == "1",
			IsHTML:  sync.IsHTML(ent),
			MetaRev: catRev(ent["category_title"]),
		}
		for _, u := range h.api.uploads[h.curKey()] {
			switch fmt.Sprint(u["real_name"]) {
			case "fig.png":
				st.Remote.Fig = true
			case "secret.csv":
				st.Remote.Secret = true
			}
		}
	}
	st.RemoteSidecar = h.observeSidecar(sync.SidecarPath(h.docPath))
	st.BaseSidecar = h.observeSidecar(sync.BaseSidecarPath(h.docPath))
	for _, name := range h.api.uploaded {
		if name == "secret.csv" {
			st.SecretUploaded = true
		}
	}
	return st
}

func valueOr(v any, def any) any {
	if v == nil {
		return def
	}
	return v
}

func (h *leanHarness) editDoc(f func(meta *frontmatter.Meta, body *string)) {
	meta, body := h.readDoc()
	f(&meta, &body)
	h.writeDoc(meta, body)
}

func (h *leanHarness) requireBody(before, op string) {
	h.tb.Helper()
	if _, after := h.readDoc(); after != before {
		h.tb.Fatalf("%s changed the local body:\nbefore %q\nafter  %q", op, before, after)
	}
}

func (h *leanHarness) exec(ev leanEvent) (string, []string) {
	h.tb.Helper()
	ent := h.entity()
	callStart, createStart, attemptStart, patchStart := len(h.api.calls), len(h.api.createdCTs), len(h.api.attempted), len(h.api.patches)
	outcome := "ok"
	switch ev.Kind {
	case "localEdit":
		h.editDoc(func(_ *frontmatter.Meta, body *string) { *body = h.concreteLocal(ev.Body) })
	case "setFormat":
		h.editDoc(func(m *frontmatter.Meta, _ *string) {
			if ev.Format == "omitted" {
				m.Delete("format")
			} else {
				m.Set("format", ev.Format)
			}
		})
	case "setListed":
		h.editDoc(func(m *frontmatter.Meta, _ *string) {
			if ev.Flag {
				m.Set("attachments", []string{"secret.csv"})
			} else {
				m.Delete("attachments")
			}
		})
	case "stripLegacyContentType":
		saved, _ := state.Load(leanBase, "experiments", strconv.Itoa(h.curID))
		if h.curID == 0 || !sync.HasBase(saved) || sync.SavedContentType(saved) != 2 {
			return "skipped", []string{}
		}
		delete(saved, "content_type")
		if err := state.Save(leanBase, "experiments", strconv.Itoa(h.curID), saved); err != nil {
			h.tb.Fatalf("save state: %v", err)
		}
	case "switchMachine":
		h.newHome()
		_ = os.Remove(sync.SidecarPath(h.docPath))
		_ = os.Remove(sync.BaseSidecarPath(h.docPath))
	case "webEdit":
		if ent == nil || fmt.Sprint(ent["locked"]) == "1" {
			return "skipped", []string{}
		}
		if leanEmbedsFig(ev.Body) {
			h.ensureFig(h.curKey())
		}
		body, ok := h.concreteRemote(h.curKey(), ev.Body)
		if !ok {
			h.tb.Fatalf("no concrete remote body for %q", ev.Body)
		}
		ent["body"] = body
	case "webEditMeta":
		rev := catRev(ent["category_title"])
		if ent == nil || rev >= 2 {
			return "skipped", []string{}
		}
		ent["category"] = rev + 1
		ent["category_title"] = fmt.Sprintf("Cat%d", rev+1)
	case "webSetLock", "webSetHtml":
		if ent == nil {
			return "skipped", []string{}
		}
		if ev.Kind == "webSetLock" {
			ent["locked"] = boolInt(ev.Flag, 1, 0)
		} else {
			ent["content_type"] = boolInt(ev.Flag, 1, 2)
		}
	case "stripId", "restoreId":
		meta, body := h.readDoc()
		if ev.Kind == "stripId" && meta.Has("id") {
			meta.Delete("id")
		} else if ev.Kind == "restoreId" && !meta.Has("id") && ent != nil {
			meta.Set("id", h.curID)
		} else {
			return "skipped", []string{}
		}
		h.writeDoc(meta, body)
	case "push":
		_, before := h.readDoc()
		outcome = h.push(ev)
		h.requireBody(before, "push")
	case "pull":
		var out, errBuf bytes.Buffer
		summary, err := sync.Pull(context.Background(), h.docPath, h.api, testConfig(), "", &out, &errBuf)
		switch {
		case err != nil:
			outcome = classifyLeanError(err)
		case summary == sync.UpToDate:
			outcome = "upToDate"
		default:
			outcome = "pulled"
		}
	case "mergeResolved":
		var out bytes.Buffer
		if err := sync.Merge(context.Background(), h.docPath, testConfig(), "", true, &out); err != nil {
			outcome = classifyLeanError(err)
		} else {
			outcome = "resolved"
		}
	default:
		h.tb.Fatalf("unknown event %q", ev.Kind)
	}
	return outcome, h.effectsSince(callStart, createStart, attemptStart, patchStart)
}

func boolInt(b bool, t, f int) int {
	if b {
		return t
	}
	return f
}

func (h *leanHarness) push(ev leanEvent) string {
	opts := sync.PushOptions{Force: ev.Force, AssumeYes: ev.AssumeYes, WorkDir: h.dir}
	switch ev.Fault.Kind {
	case "uploadFails":
		h.api.failUploadOnce = true
	case "patchFails":
		h.api.failPatchOnce = true
	case "responseLost":
		h.api.failVerifyOnce = true
	case "lockAfterPatch":
		h.api.patchTransform = func(doc map[string]any) map[string]any {
			doc = categoryTransform(doc)
			doc["locked"] = 1
			return doc
		}
	case "concurrentEdit":
		targetGet := 2
		if m, _ := h.readDoc(); !m.Has("id") {
			targetGet = 1
		}
		gets := 0
		h.api.onGet = func(entity string, eid int) {
			gets++
			if gets != targetGet {
				return
			}
			key := fmt.Sprintf("%s/%d", entity, eid)
			if leanEmbedsFig(ev.Fault.Body) {
				h.ensureFig(key)
			}
			body, ok := h.concreteRemote(key, ev.Fault.Body)
			if !ok {
				h.tb.Fatalf("no concrete remote body for %q", ev.Fault.Body)
			}
			doc := maps.Clone(h.api.entities[key])
			doc["body"] = body
			doc["content_type"] = boolInt(ev.Fault.IsHTML, 1, 2)
			doc["locked"] = boolInt(ev.Fault.Locked, 1, 0)
			h.api.entities[key] = doc
		}
	}
	var out, errBuf bytes.Buffer
	_, err := sync.Push(context.Background(), h.docPath, h.api, testConfig(), opts, &out, &errBuf)
	h.resetFaults()
	meta, _ := h.readDoc()
	if meta.Has("id") {
		id, _ := strconv.Atoi(fmt.Sprint(meta.Values["id"]))
		h.curID = id
	}
	if err != nil {
		return classifyLeanError(err)
	}
	return "pushed"
}

func (h *leanHarness) effectsSince(callStart, createStart, attemptStart, patchStart int) []string {
	effects := []string{}
	ci, ai, pi := createStart, attemptStart, patchStart
	for _, c := range h.api.calls[callStart:] {
		switch {
		case strings.HasPrefix(c, "get:"):
			effects = append(effects, "getEntity")
		case c == "create":
			effects = append(effects, fmt.Sprintf("createEntity:%d", h.api.createdCTs[ci]))
			ci++
		case c == "upload":
			if h.api.attempted[ai] == "secret.csv" {
				effects = append(effects, "uploadSecret")
			} else {
				effects = append(effects, "uploadRegular")
			}
			ai++
		case c == "patch":
			p := h.api.patches[pi]
			pi++
			effects = append(effects, fmt.Sprintf("patchEntity:%v:%s", p["content_type"], abstractLeanBody(fmt.Sprint(valueOr(p["body"], "")))))
		}
	}
	return effects
}

func classifyLeanError(err error) string {
	msg := err.Error()
	for _, c := range []struct{ needle, outcome string }{
		{"upload failed", "interrupted"},
		{"patch failed", "interrupted"},
		{"verify failed", "interrupted"},
		{"refusing to push an empty body", "refusedEmptyBody"},
		{"already tracked", "refusedTrackedPath"},
		{"is locked", "refusedLocked"},
		{"mode mismatch", "refusedModeMismatch"},
		{"remote mode changed", "refusedModeMismatch"},
		{"format switch requires confirmation", "refusedConfirmSwitch"},
		{"base unavailable; remote written", "noBaseConflict"},
		{"base unavailable", "refusedNoBase"},
		{"refusing to overwrite existing file at sidecar path", "refusedSidecar"},
		{"remote changed", "conflict"},
		{"local changes conflict", "conflict"},
		{"remote edit touches local-only comments or markup", "conflict"},
		{"id is required", "refusedNoId"},
		{"no conflict to merge", "refusedNoConflict"},
	} {
		if strings.Contains(msg, c.needle) {
			return c.outcome
		}
	}
	return "error:" + msg
}

func (h *leanHarness) check(i int, ev leanEvent, want leanStep, gotOutcome string, gotEffects []string) {
	h.tb.Helper()
	h.history = append(h.history, fmt.Sprintf("%d %s -> %s %v", i, ev.encodeString(), want.Outcome, normalizeLeanEffects(want.Effects)))
	got := h.observe()
	wantEffects := normalizeLeanEffects(want.Effects)
	if gotOutcome != want.Outcome || !reflect.DeepEqual(got, want.State) || !reflect.DeepEqual(gotEffects, wantEffects) {
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want.State)
		h.tb.Fatalf("history:\n%s\nstep %d %+v diverged\noutcome go=%s lean=%s\neffects go=%v lean=%v\ngo   %s\nlean %s", strings.Join(h.history, "\n"), i, ev.encodeString(), gotOutcome, want.Outcome, gotEffects, wantEffects, gj, wj)
	}
	if !got.Doc.Listed && got.Saved.RememberedSecret {
		local, err := plan.LocalCandidates(h.concreteLocal("link_secret"), h.dir, nil, nil, nil)
		if err != nil {
			h.tb.Fatalf("plan.LocalCandidates: %v", err)
		}
		res, err := plan.ApproveFromLocalSources(local, h.dir, nil, []string{"secret.csv"}, nil)
		if err != nil {
			h.tb.Fatalf("plan.ApproveFromLocalSources: %v", err)
		}
		for _, ap := range res.Files {
			if filepath.Base(ap.Path()) == "secret.csv" {
				h.tb.Fatalf("step %d: secret.csv approved despite remembered remote path", i)
			}
		}
	}
}

func leanOraclePath() string {
	p := filepath.Join("..", "..", "spec", "lean", ".lake", "build", "bin", "oracle")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	return p
}

type leanOracle struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func leanOracleBin(t *testing.T) string {
	t.Helper()
	path := leanOraclePath()
	if _, err := os.Stat(path); err != nil {
		if os.Getenv("ELPORT_REQUIRE_LEAN_ORACLE") == "1" {
			t.Fatalf("lean oracle missing at %s (run 'lake build' in spec/lean): %v", path, err)
		}
		return ""
	}
	return path
}

func startLeanOracle(t *testing.T) *leanOracle {
	t.Helper()
	path := leanOracleBin(t)
	if path == "" {
		return nil
	}
	cmd := exec.Command(path)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start oracle: %v", err)
	}
	o := &leanOracle{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20)}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Wait()
	})
	return o
}

func (o *leanOracle) run(tb leanTB, st json.RawMessage, events []any) json.RawMessage {
	tb.Helper()
	req, err := json.Marshal(map[string]any{"state": st, "events": events})
	if err != nil {
		tb.Fatalf("marshal request: %v", err)
	}
	if _, err := o.in.Write(append(req, '\n')); err != nil {
		tb.Fatalf("write oracle: %v", err)
	}
	line, err := o.out.ReadBytes('\n')
	if err != nil {
		tb.Fatalf("read oracle: %v", err)
	}
	if bytes.HasPrefix(line, []byte(`{"error"`)) {
		tb.Fatalf("oracle error: %s for %s", line, req)
	}
	return line
}

var leanCoreOutcomes = []string{"pushed", "conflict", "refusedLocked", "refusedTrackedPath", "refusedModeMismatch", "refusedConfirmSwitch", "interrupted", "pulled", "noBaseConflict", "resolved"}

func TestLeanTracesReplayAgainstGoSync(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "lean")
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no Lean traces in testdata/lean")
	}
	if bin := leanOracleBin(t); bin != "" {
		if out, err := exec.Command(bin, "check-scenarios", dir).CombinedOutput(); err != nil {
			t.Fatalf("%s\ntestdata/lean is out of sync with Elport/Scenarios.lean: regenerate with 'lake exe oracle scenarios ../../testdata/lean' in spec/lean (%v)", out, err)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	hits := map[string]bool{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var tr leanTraceFile
		if err := json.Unmarshal(raw, &tr); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		var steps []leanStep
		if err := json.Unmarshal(tr.Steps, &steps); err != nil {
			t.Fatalf("parse steps of %s: %v", file, err)
		}
		if len(steps) != len(tr.Events) || len(steps) == 0 {
			t.Fatalf("%s has %d events and %d steps", file, len(tr.Events), len(steps))
		}
		for _, st := range steps {
			hits[st.Outcome] = true
		}
		t.Run(filepath.Base(file), func(t *testing.T) {
			h := newLeanHarness(t, t.TempDir())
			var init leanState
			if err := json.Unmarshal(tr.State, &init); err != nil {
				t.Fatalf("parse initial state: %v", err)
			}
			if got := h.observe(); !reflect.DeepEqual(got, init) {
				t.Fatalf("initial state mismatch: go %+v lean %+v", got, init)
			}
			for i, rawEv := range tr.Events {
				ev, err := decodeLeanEvent(rawEv)
				if err != nil {
					t.Fatal(err)
				}
				outcome, effects := h.exec(ev)
				h.check(i, ev, steps[i], outcome, effects)
			}
		})
	}
	for _, k := range append(leanCoreOutcomes, "refusedSidecar", "refusedNoBase", "refusedEmptyBody", "refusedNoConflict", "upToDate") {
		if !hits[k] {
			t.Errorf("no scenario in testdata/lean reaches outcome %q", k)
		}
	}
}

var (
	leanLocalBodies  = []string{"", "v1", "v1|comment", "v2", "v2", "v3", "v3", "link_secret", "link_secret", "web_1"}
	leanRemoteHTMLs  = []string{"", "v1|html", "v1|html_raw", "v2|html", "v3|html", "web_html_1", "web_html_2", "link_secret|html", "bt_html_secret"}
	leanRemoteMDs    = []string{"", "v1|norm", "v2|norm", "v3|norm", "link_secret|norm"}
	leanRemoteBodies = append(append([]string{}, leanRemoteHTMLs...), leanRemoteMDs...)
)

func drawLeanEvent(t *rapid.T, cur leanState) leanEvent {
	if cur.RemoteSidecar != nil && rapid.IntRange(0, 3).Draw(t, "mergeNow") == 0 {
		return leanEvent{Kind: "mergeResolved"}
	}
	switch rapid.IntRange(0, 99).Draw(t, "kind") / 5 {
	case 0:
		return leanEvent{Kind: "localEdit", Body: rapid.SampledFrom(leanLocalBodies).Draw(t, "body")}
	case 1:
		return leanEvent{Kind: "setFormat", Format: rapid.SampledFrom([]string{"omitted", "markdown", "html"}).Draw(t, "format")}
	case 2:
		if rapid.Bool().Draw(t, "listedOrLegacy") {
			return leanEvent{Kind: "setListed", Flag: rapid.Bool().Draw(t, "listed")}
		}
		return leanEvent{Kind: "stripLegacyContentType"}
	case 3:
		switch rapid.IntRange(0, 2).Draw(t, "idOrMachine") {
		case 0:
			return leanEvent{Kind: "switchMachine"}
		case 1:
			return leanEvent{Kind: "stripId"}
		default:
			return leanEvent{Kind: "restoreId"}
		}
	case 4, 5:
		pool := leanRemoteMDs
		if cur.Remote.IsHTML {
			pool = leanRemoteHTMLs
		}
		return leanEvent{Kind: "webEdit", Body: rapid.SampledFrom(pool).Draw(t, "webBody")}
	case 6:
		if rapid.Bool().Draw(t, "webMeta") {
			return leanEvent{Kind: "webEditMeta"}
		}
		return leanEvent{Kind: "webSetLock", Flag: !cur.Remote.Locked}
	case 7, 8:
		return leanEvent{Kind: "pull"}
	case 9:
		if rapid.Bool().Draw(t, "mergeOrMode") {
			return leanEvent{Kind: "mergeResolved"}
		}
		return leanEvent{Kind: "webSetHtml", Flag: !cur.Remote.IsHTML}
	default:
		ev := leanEvent{
			Kind:      "push",
			Force:     rapid.IntRange(0, 3).Draw(t, "force") == 0,
			AssumeYes: rapid.Bool().Draw(t, "assumeYes"),
			Fault:     leanFault{Kind: "none"},
		}
		switch rapid.IntRange(0, 11).Draw(t, "fault") {
		case 0:
			ev.Fault.Kind = "uploadFails"
		case 1:
			ev.Fault.Kind = "patchFails"
		case 2:
			ev.Fault.Kind = "responseLost"
		case 3:
			ev.Fault.Kind = "lockAfterPatch"
		case 4, 5:
			isHTML := cur.Remote.IsHTML
			if rapid.IntRange(0, 4).Draw(t, "raceFlip") == 0 {
				isHTML = !isHTML
			}
			pool := leanRemoteMDs
			if isHTML {
				pool = leanRemoteHTMLs
			}
			ev.Fault = leanFault{
				Kind:   "concurrentEdit",
				Body:   rapid.SampledFrom(pool).Draw(t, "raceBody"),
				IsHTML: isHTML,
				Locked: rapid.IntRange(0, 4).Draw(t, "raceLock") == 0,
			}
		}
		return ev
	}
}

type leanWorkerResult struct {
	Runs int            `json:"runs"`
	Hits map[string]int `json:"hits"`
}

func flagIsDefault(name string) bool {
	f := flag.Lookup(name)
	return f == nil || f.Value.String() == f.DefValue
}

func rapidSeedUnset() bool {
	f := flag.Lookup("rapid.seed")
	return f == nil || f.Value.String() == "0"
}

func forwardedRapidFlags() []string {
	var extra []string
	flag.Visit(func(f *flag.Flag) {
		if !strings.HasPrefix(f.Name, "rapid.") || f.Name == "rapid.checks" || f.Name == "rapid.seed" {
			return
		}
		extra = append(extra, fmt.Sprintf("-%s=%s", f.Name, f.Value.String()))
	})
	return extra
}

func runLeanDifferentialParallel(t *testing.T, workers, total int) (int, map[string]int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	dir := t.TempDir()
	baseSeed := uint64(time.Now().UnixNano())
	if baseSeed == 0 {
		baseSeed = 1
	}
	extraFlags := forwardedRapidFlags()
	ctx := t.Context()
	var workerTimeout string
	if deadline, ok := t.Deadline(); ok {
		rem := time.Until(deadline)
		if rem > 15*time.Second {
			rem -= 10 * time.Second
		} else if rem > 2*time.Second {
			rem -= time.Second
		}
		if rem > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, rem)
			defer cancel()
			workerTimeout = rem.Round(time.Second).String()
			if workerTimeout == "0s" {
				workerTimeout = "1s"
			}
		}
	}
	type outcome struct {
		out []byte
		err error
		res leanWorkerResult
	}
	results := make([]outcome, workers)
	var wg stdsync.WaitGroup
	for w := range workers {
		chunk := total / workers
		if w < total%workers {
			chunk++
		}
		hitsFile := filepath.Join(dir, fmt.Sprintf("worker-%d.json", w))
		seed := baseSeed + uint64(w)*0x9e3779b97f4a7c15
		if seed == 0 {
			seed = uint64(w + 1)
		}
		wg.Add(1)
		go func(idx, checks int, seed uint64, hitsFile string) {
			defer wg.Done()
			args := []string{
				"-test.run=^TestLeanOracleDifferentialWithGoSync$",
				fmt.Sprintf("-rapid.checks=%d", checks),
				fmt.Sprintf("-rapid.seed=%d", seed),
			}
			if workerTimeout != "" {
				args = append(args, "-test.timeout="+workerTimeout)
			}
			args = append(args, extraFlags...)
			cmd := exec.CommandContext(ctx, exe, args...)
			cmd.Env = append(os.Environ(),
				"ELPORT_LEAN_DIFF_WORKER=1",
				"ELPORT_LEAN_HITS_FILE="+hitsFile,
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				results[idx] = outcome{out: out, err: err}
				return
			}
			raw, readErr := os.ReadFile(hitsFile)
			if readErr != nil {
				results[idx] = outcome{out: out, err: fmt.Errorf("read worker result: %w", readErr)}
				return
			}
			var res leanWorkerResult
			if unmarshalErr := json.Unmarshal(raw, &res); unmarshalErr != nil {
				results[idx] = outcome{out: out, err: fmt.Errorf("decode worker result: %w", unmarshalErr)}
				return
			}
			results[idx] = outcome{out: out, res: res}
		}(w, chunk, seed, hitsFile)
	}
	wg.Wait()
	runs := 0
	hits := map[string]int{}
	for w, r := range results {
		if r.err != nil {
			t.Fatalf("lean differential worker %d failed: %v\n%s", w, r.err, r.out)
		}
		runs += r.res.Runs
		for k, v := range r.res.Hits {
			hits[k] += v
		}
	}
	return runs, hits
}

func TestLeanOracleDifferentialWithGoSync(t *testing.T) {
	if leanOracleBin(t) == "" {
		t.Skip("lean oracle not built; run 'lake build' in spec/lean (ELPORT_REQUIRE_LEAN_ORACLE=1 makes this fatal)")
	}
	const defaultChecks = 1000
	workers := min(runtime.GOMAXPROCS(0), 4)
	if os.Getenv("ELPORT_LEAN_DIFF_WORKER") == "" && !testing.Short() && workers > 1 &&
		flagIsDefault("rapid.checks") && rapidSeedUnset() && flagIsDefault("rapid.failfile") {
		runs, hits := runLeanDifferentialParallel(t, workers, defaultChecks)
		logAndCheckLeanOutcomes(t, runs, hits)
		return
	}
	oracle := startLeanOracle(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	root := t.TempDir()
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == f.DefValue && !testing.Short() {
		_ = f.Value.Set(strconv.Itoa(defaultChecks))
		defer func() { _ = f.Value.Set(f.DefValue) }()
	}
	hits := map[string]int{}
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		h := newLeanHarness(rt, filepath.Join(root, strconv.Itoa(runs)))
		cur := h.observe()
		curJSON, _ := json.Marshal(cur)
		n := rapid.IntRange(5, 25).Draw(rt, "steps")
		for i := 0; i < n; i++ {
			ev := drawLeanEvent(rt, cur)
			line := oracle.run(rt, curJSON, []any{ev.encode()})
			var steps []leanStep
			var rawSteps []json.RawMessage
			if err := json.Unmarshal(line, &steps); err != nil || len(steps) != 1 {
				rt.Fatalf("bad oracle output %s: %v", line, err)
			}
			_ = json.Unmarshal(line, &rawSteps)
			outcome, effects := h.exec(ev)
			h.check(i, ev, steps[0], outcome, effects)
			hits[steps[0].Outcome]++
			cur = steps[0].State
			var wrapped struct {
				State json.RawMessage `json:"state"`
			}
			_ = json.Unmarshal(rawSteps[0], &wrapped)
			curJSON = wrapped.State
		}
	})
	if hitsFile := os.Getenv("ELPORT_LEAN_HITS_FILE"); hitsFile != "" {
		raw, err := json.Marshal(leanWorkerResult{Runs: runs, Hits: hits})
		if err != nil {
			t.Fatalf("marshal worker result: %v", err)
		}
		if err := os.WriteFile(hitsFile, raw, 0o600); err != nil {
			t.Fatalf("write worker result: %v", err)
		}
		return
	}
	logAndCheckLeanOutcomes(t, runs, hits)
}

func logAndCheckLeanOutcomes(t *testing.T, runs int, hits map[string]int) {
	t.Helper()
	var names []string
	for k := range hits {
		names = append(names, fmt.Sprintf("%s=%d", k, hits[k]))
	}
	sort.Strings(names)
	t.Logf("outcomes after %d runs: %s", runs, strings.Join(names, " "))
	if testing.Short() || runs < 1000 {
		return
	}
	for _, k := range leanCoreOutcomes {
		if hits[k] == 0 {
			t.Errorf("randomized traces never reached outcome %q", k)
		}
	}
}

func (ev leanEvent) encodeString() string {
	raw, _ := json.Marshal(ev.encode())
	return string(raw)
}

func docLinksKey(raw any) string {
	m, _ := raw.(map[string]any)
	var keys []string
	for sent, fams := range m {
		file := "?" + sent
		if strings.Contains(sent, "fig.png") {
			file = "fig"
		} else if strings.Contains(sent, "secret.csv") {
			file = "secret"
		}
		fm, _ := fams.(map[string]any)
		for fam := range fm {
			keys = append(keys, file+"."+fam)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "+")
}
