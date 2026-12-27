package transclude

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	xnethtml "golang.org/x/net/html"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/youthesame/elport/internal/frontmatter"
)

type Reference struct {
	Path     string
	Start    int
	End      int
	File     string
	Fragment string
	Kind     string
	Doc      string
}

type Upload struct {
	ID         int            `json:"id"`
	RealName   string         `json:"real_name"`
	LongName   string         `json:"long_name"`
	Storage    int            `json:"storage"`
	ElportName string         `json:"elport_name,omitempty"`
	Extra      map[string]any `json:"-"`
}

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

var keptHTMLAttributes = map[string]bool{
	"href":    true,
	"src":     true,
	"colspan": true,
	"rowspan": true,
}

func Fold(name string) string {
	return cases.Fold().String(norm.NFC.String(name))
}

func isWindowsDrive(value string) bool {
	return len(value) >= 3 && isASCIIAlpha(value[0]) && value[1] == ':' && (value[2] == '/' || value[2] == '\\')
}

func HasScheme(value string) bool {
	if isWindowsDrive(value) || value == "" || !isASCIIAlpha(value[0]) {
		return false
	}
	for i := 1; i < len(value); i++ {
		ch := value[i]
		if ch == ':' {
			return true
		}
		if !isASCIIAlpha(ch) && (ch < '0' || ch > '9') && ch != '+' && ch != '.' && ch != '-' {
			return false
		}
	}
	return false
}

func BarePaths(text string) []string {
	refs := Extract(text)
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		if r.Path != "" && !strings.HasPrefix(r.Path, "#") && !strings.Contains(r.Path, "?") && !HasScheme(r.Path) {
			out = append(out, r.Path)
		}
	}
	return out
}

func BareHTMLPaths(htmlText string) []string {
	var out []string
	for _, p := range ExtractHTMLURLs(htmlText) {
		if !strings.HasPrefix(p, "#") && !strings.Contains(p, "?") && !HasScheme(p) {
			out = append(out, p)
		}
	}
	return out
}

func ExtractHTMLURLs(htmlText string) []string {
	z := xnethtml.NewTokenizer(strings.NewReader(htmlText))
	var out []string
	for {
		tt := z.Next()
		if tt == xnethtml.ErrorToken {
			break
		}
		if tt != xnethtml.StartTagToken && tt != xnethtml.SelfClosingTagToken {
			continue
		}
		_, hasAttr := z.TagName()
		for hasAttr {
			var k, v []byte
			k, v, hasAttr = z.TagAttr()
			attr := string(k)
			if attr != "src" && attr != "href" {
				continue
			}
			p := trimSpaceBytes(string(v))
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func BarePathsForMode(body string, contentType int) []string {
	if contentType == 1 {
		return BareHTMLPaths(body)
	}
	return BarePaths(body)
}

func hasHiddenPart(parts []string) bool {
	for _, p := range parts {
		if strings.HasPrefix(p, ".") && p != "." && p != ".." {
			return true
		}
	}
	return false
}

func splitRawParts(p string) []string {
	vol := filepath.VolumeName(p)
	rest := strings.TrimPrefix(p, vol)
	raw := strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' })
	if vol != "" {
		return append([]string{vol}, raw...)
	}
	return raw
}

func splitPathParts(p string) []string {
	return splitRawParts(filepath.Clean(p))
}

func splitSegments(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
}

func resolveJoinedNonStrict(base, rel string) string {
	if filepath.IsAbs(rel) {
		vol := filepath.VolumeName(rel)
		return resolveUnder(vol+string(filepath.Separator), strings.TrimPrefix(rel, vol))
	}
	return resolveUnder(ResolveNonStrict(base), rel)
}

func resolveUnder(cur, rest string) string {
	segs := splitSegments(rest)
	if len(segs) > 0 && !slices.Contains(segs, "..") && !strings.ContainsRune(rest, '\\') {
		if resolved, err := filepath.EvalSymlinks(filepath.Join(cur, rest)); err == nil {
			return filepath.Clean(resolved)
		}
	}
	for _, seg := range segs {
		if seg == "." {
			continue
		}
		if seg == ".." {
			if resolved, err := filepath.EvalSymlinks(cur); err == nil {
				cur = resolved
			}
			cur = filepath.Dir(cur)
			continue
		}
		cur = filepath.Join(cur, seg)
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			cur = resolved
		}
	}
	return cur
}

func ResolveNonStrict(p string) string {
	if filepath.IsAbs(p) {
		return resolveJoinedNonStrict("", p)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return filepath.Clean(p)
	}
	return resolveJoinedNonStrict(cwd, p)
}

type docRoot struct {
	dir      string
	resolved string
}

func newDocRoot(docDir string) docRoot {
	return docRoot{dir: docDir, resolved: ResolveNonStrict(docDir)}
}

func (d docRoot) join(rel string) string {
	if filepath.IsAbs(rel) {
		return resolveJoinedNonStrict("", rel)
	}
	return resolveUnder(d.resolved, rel)
}

func (d docRoot) hiddenAsWritten(raw string) bool {
	if !filepath.IsAbs(raw) {
		return hasHiddenPart(splitSegments(raw))
	}
	rawParts := splitRawParts(raw)
	below := func(base string) []string {
		baseParts := splitPathParts(base)
		shared := 0
		for shared < len(rawParts) && shared < len(baseParts) && rawParts[shared] == baseParts[shared] {
			shared++
		}
		return rawParts[shared:]
	}
	absDoc, err := filepath.Abs(d.dir)
	if err != nil {
		absDoc = d.dir
	}
	return hasHiddenPart(below(absDoc)) && hasHiddenPart(below(d.resolved))
}

func (d docRoot) exposesHidden(raw, target string) bool {
	if d.hiddenAsWritten(raw) {
		return true
	}
	rootParts := splitPathParts(d.resolved)
	targetParts := splitPathParts(target)
	shared := 0
	for shared < len(rootParts) && shared < len(targetParts) && rootParts[shared] == targetParts[shared] {
		shared++
	}
	return hasHiddenPart(targetParts[shared:])
}

func ExposesHidden(docDir, raw, target string) bool {
	return newDocRoot(docDir).exposesHidden(raw, target)
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func onDiskSpelling(root string, rel string, cache map[string][]string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	current := root
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		entries, ok := cache[current]
		if !ok {
			dirEntries, err := os.ReadDir(current)
			if err != nil {
				return "", false
			}
			entries = make([]string, 0, len(dirEntries))
			for _, de := range dirEntries {
				entries = append(entries, de.Name())
			}
			cache[current] = entries
		}
		found := ""
		for _, e := range entries {
			if e == part {
				found = e
				break
			}
		}
		if found == "" {
			folded := Fold(part)
			candStat, err := os.Stat(filepath.Join(current, part))
			if err != nil {
				return "", false
			}
			for _, e := range entries {
				if Fold(e) == folded {
					eStat, err := os.Stat(filepath.Join(current, e))
					if err == nil && os.SameFile(eStat, candStat) {
						found = e
						break
					}
				}
			}
		}
		if found == "" {
			return "", false
		}
		out = append(out, found)
		current = filepath.Join(current, found)
	}
	return strings.Join(out, "/"), true
}

func isRelativeTo(target, root string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func candidate(root docRoot, value string, ignore []IgnoreLayer, dirCache map[string][]string) (string, string, string) {
	if value == "" || strings.HasPrefix(value, "#") || HasScheme(value) {
		return "", "", ""
	}
	if strings.Contains(value, "?") {
		return "", "has a query string", ""
	}
	raw := value
	p := root.join(raw)
	fragment := ""
	if !isRegularFile(p) && strings.Contains(raw, "#") {
		before, after, _ := strings.Cut(raw, "#")
		raw = before
		fragment = "#" + after
		p = root.join(raw)
	}
	if !isRegularFile(p) {
		return "", "no such file", ""
	}
	if root.exposesHidden(raw, p) {
		return "", "hidden path", ""
	}
	rel, inside := isRelativeTo(p, root.resolved)
	if !inside {
		return p, "", fragment
	}
	onDisk, ok := onDiskSpelling(root.resolved, rel, dirCache)
	if !ok {
		return "", "cannot be read", ""
	}
	relPosix := filepath.ToSlash(rel)
	if Ignored(relPosix, ignore) || Ignored(onDisk, ignore) {
		return "", "", ""
	}
	return filepath.Join(root.resolved, filepath.FromSlash(onDisk)), "", fragment
}

func linkedDocument(root docRoot, value string) (string, string, bool, error) {
	if value == "" || strings.HasPrefix(value, "#") || strings.Contains(value, "?") || HasScheme(value) {
		return "", "", false, nil
	}
	raw, frag, hasFrag := strings.Cut(value, "#")
	target := root.join(raw)
	if !isRegularFile(target) || root.exposesHidden(raw, target) {
		return "", "", false, nil
	}
	f, err := os.Open(target)
	if err != nil {
		return "", "", false, nil
	}
	var head [6]byte
	n, _ := f.Read(head[:])
	_ = f.Close()
	if !frontmatter.HasOpener(head[:n]) {
		return "", "", false, nil
	}
	rawBytes, err := os.ReadFile(target)
	if err != nil || !utf8.Valid(rawBytes) {
		return "", "", false, nil
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(string(rawBytes), "\r\n", "\n"), "\r", "\n")
	meta, _, err := frontmatter.Parse(normalized)
	if err != nil || meta.Len() == 0 {
		return "", "", false, nil
	}
	prof, _ := meta.Values["profile"].(string)
	if !meta.Has("id") || prof == "" {
		return "", "", false, fmt.Errorf("linked document has no id or profile yet; push it first: %s", raw)
	}
	fragment := ""
	if hasFrag {
		fragment = "#" + frag
	}
	return target, fragment, true, nil
}

func filesEqual(a, b string) bool {
	ba, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	bb, err := os.ReadFile(b)
	if err != nil {
		return false
	}
	return bytes.Equal(ba, bb)
}

func planWithMask(text, m, docDir string, ignore []IgnoreLayer, warn io.Writer, bestEffort bool) ([]Reference, error) {
	dirCache := map[string][]string{}
	root := newDocRoot(docDir)
	for _, dest := range scanReferenceDefinitions(m) {
		if cand, _, _ := candidate(root, dest, ignore, dirCache); cand != "" && warn != nil {
			_, _ = fmt.Fprintf(warn, "warning: reference-style link not uploaded (elport rewrites inline links only): %s\n", dest)
		}
	}
	refs := extractWithMask(text, m)
	names := map[string]string{}
	for i := range refs {
		docPath, docFrag, isDoc, err := linkedDocument(root, refs[i].Path)
		if err != nil {
			if bestEffort {
				continue
			}
			return nil, err
		}
		if isDoc {
			refs[i].Doc = docPath
			refs[i].Fragment = docFrag
			continue
		}
		p, why, frag := candidate(root, refs[i].Path, ignore, dirCache)
		if why != "" && warn != nil {
			_, _ = fmt.Fprintf(warn, "warning: local reference not uploaded (%s): %s\n", why, refs[i].Path)
		}
		if p != "" {
			nameKey := Fold(filepath.Base(p))
			if prev, exists := names[nameKey]; exists && prev != p {
				if !filesEqual(prev, p) {
					if bestEffort {
						continue
					}
					return nil, fmt.Errorf("basename collision: %s", filepath.Base(p))
				}
				p = prev
			}
			names[nameKey] = p
			refs[i].File = p
			refs[i].Fragment = frag
		}
	}
	return refs, nil
}

func Plan(text, docDir string, ignore []IgnoreLayer, warn io.Writer) ([]Reference, error) {
	return planWithMask(text, masked(text), docDir, ignore, warn, false)
}

func PlanHTML(text, docDir string, ignore []IgnoreLayer, warn io.Writer) ([]Reference, error) {
	return planWithMask(text, maskedWithMath(text), docDir, ignore, warn, false)
}

func PlanHTMLBestEffort(text, docDir string, ignore []IgnoreLayer) []Reference {
	refs, _ := planWithMask(text, maskedWithMath(text), docDir, ignore, nil, true)
	return refs
}

func ListedFiles(entries []string, docDir string, ignore []IgnoreLayer, referenced []string) ([]string, error) {
	dirCache := map[string][]string{}
	names := map[string]string{}
	for _, f := range referenced {
		names[Fold(filepath.Base(f))] = f
	}
	seen := map[string]bool{}
	var out []string
	root := newDocRoot(docDir)
	for _, entry := range entries {
		p, _, frag := candidate(root, entry, ignore, dirCache)
		if p == "" || frag != "" {
			return nil, fmt.Errorf("attachments: cannot upload %s (must be a file, not hidden or ignored)", entry)
		}
		nameKey := Fold(filepath.Base(p))
		if prev, exists := names[nameKey]; exists {
			if prev != p && !filesEqual(prev, p) {
				return nil, fmt.Errorf("basename collision: %s", filepath.Base(p))
			}
			p = prev
		} else {
			names[nameKey] = p
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func ResolveLocalPaths(paths []string, docDir string, ignore []IgnoreLayer) map[string]bool {
	dirCache := map[string][]string{}
	out := map[string]bool{}
	root := newDocRoot(docDir)
	for _, val := range paths {
		if p, _, _ := candidate(root, val, ignore, dirCache); p != "" {
			out[p] = true
		}
	}
	return out
}

func ReplaceSpans(text string, refs []Reference, urls map[string]string) string {
	resolved := map[string]string{}
	resolve := func(p string) string {
		r, ok := resolved[p]
		if !ok {
			r = ResolveNonStrict(p)
			resolved[p] = r
		}
		return r
	}
	normalized := make(map[string]string, len(urls))
	for k, v := range urls {
		normalized[resolve(k)] = v
	}
	var b strings.Builder
	pos := 0
	for _, r := range refs {
		if r.Start < pos {
			continue
		}
		target := r.File
		if target == "" {
			target = r.Doc
		}
		if target == "" {
			continue
		}
		replacement, ok := normalized[resolve(target)]
		if !ok {
			continue
		}
		b.WriteString(text[pos:r.Start])
		b.WriteString(replacement)
		b.WriteString(r.Fragment)
		pos = r.End
	}
	b.WriteString(text[pos:])
	return b.String()
}

func DownloadURL(baseURL string, upload Upload) string {
	storage := upload.Storage
	if storage == 0 {
		storage = 1
	}
	return strings.TrimRight(baseURL, "/") + "/app/download.php?f=" +
		url.QueryEscape(upload.LongName) + "&name=" +
		url.QueryEscape(upload.RealName) + "&storage=" +
		strconv.Itoa(storage)
}

func firstNonEmptyQueryParam(q url.Values, key string) string {
	for _, v := range q[key] {
		if v != "" {
			return v
		}
	}
	return ""
}

func ParseDownloadURL(value string) (string, string, string, bool) {
	u, err := url.Parse(html.UnescapeString(value))
	if err != nil {
		return "", "", "", false
	}
	q := u.Query()
	f := firstNonEmptyQueryParam(q, "f")
	name := firstNonEmptyQueryParam(q, "name")
	storage := firstNonEmptyQueryParam(q, "storage")
	if f == "" || name == "" || storage == "" {
		return "", "", "", false
	}
	return f, name, storage, true
}

func destinationSpan(text string, r Reference) byteSpan {
	start, end := r.Start, r.End
	if r.Kind == "angle" {
		start++
		end--
	}
	for start < end {
		ru, size := utf8.DecodeRuneInString(text[start:end])
		if !pyIsSpace(ru) {
			break
		}
		start += size
	}
	for end > start {
		ru, size := utf8.DecodeLastRuneInString(text[start:end])
		if !pyIsSpace(ru) {
			break
		}
		end -= size
	}
	return byteSpan{start: start, end: end}
}

func isDownloadPrecedingForbidden(s string, pos int) bool {
	if pos <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:pos])
	if pyIsWord(r) {
		return true
	}
	switch r {
	case '/', '.', ':', '%', '-':
		return true
	default:
		return false
	}
}

func findDownloadURLSpans(maskedText, baseURL string) []byteSpan {
	rootPrefix := strings.TrimRight(baseURL, "/") + "/"
	const marker = "app/download.php?"
	var spans []byteSpan
	pos := 0
	for pos < len(maskedText) {
		idx := strings.Index(maskedText[pos:], marker)
		if idx < 0 {
			break
		}
		mStart := pos + idx
		start := mStart
		if mStart >= len(rootPrefix) && maskedText[mStart-len(rootPrefix):mStart] == rootPrefix {
			start = mStart - len(rootPrefix)
		}
		if isDownloadPrecedingForbidden(maskedText, start) {
			pos = mStart + len(marker)
			continue
		}
		end := mStart + len(marker)
		for end < len(maskedText) {
			r, size := utf8.DecodeRuneInString(maskedText[end:])
			if pyIsSpace(r) || r == '"' || r == '\'' || r == '<' || r == '>' || r == ')' {
				break
			}
			end += size
		}
		spans = append(spans, byteSpan{start: start, end: end})
		pos = end
	}
	return spans
}

func hasUnsafeMarkdownNameChar(name string) bool {
	for _, r := range name {
		if pyIsSpace(r) || r == '(' || r == ')' {
			return true
		}
	}
	return false
}

func Reverse(text string, uploads []Upload, baseURL string) (string, []Upload) {
	return ReverseAllowed(text, uploads, baseURL, nil)
}

func ReverseAllowed(text string, uploads []Upload, baseURL string, allowUpload func(Upload) bool) (string, []Upload) {
	m := masked(text)
	refs := extractWithMask(text, m)
	byF := make(map[string]int, len(uploads))
	for i, u := range uploads {
		byF[u.LongName] = i
	}
	var b strings.Builder
	pos := 0
	var placed []Upload
	placedIdx := map[int]bool{}
	for _, ref := range refs {
		sp := destinationSpan(text, ref)
		if sp.start < pos || sp.end <= sp.start {
			continue
		}
		rawURL := text[sp.start:sp.end]
		if strings.Contains(rawURL, "#") {
			continue
		}
		kind, f, frag, ok := CanonicalServerTarget(rawURL, baseURL)
		if !ok || kind != "upload" || frag != "" {
			continue
		}
		uIdx, ok := byF[f]
		if !ok {
			continue
		}
		upload := uploads[uIdx]
		if allowUpload != nil && !allowUpload(upload) {
			if strings.TrimSpace(baseURL) != "" {
				full := DownloadURL(baseURL, upload)
				if ref.Kind == "html" {
					full = html.EscapeString(full)
					prev := sp.start - 1
					for prev >= 0 {
						r, size := utf8.DecodeLastRuneInString(text[:prev+1])
						if !pyIsSpace(r) {
							break
						}
						prev -= size
					}
					if prev < 0 || (text[prev] != '"' && text[prev] != '\'') {
						full = `"` + full + `"`
					}
				}
				b.WriteString(text[pos:sp.start])
				b.WriteString(full)
				pos = sp.end
			}
			continue
		}
		name := UploadName(upload)
		if strings.Contains(name, "#") {
			continue
		}
		if ref.Kind == "markdown" && hasUnsafeMarkdownNameChar(name) {
			name = "<" + name + ">"
		} else if ref.Kind == "html" {
			name = html.EscapeString(name)
			prev := sp.start - 1
			for prev >= 0 {
				r, size := utf8.DecodeLastRuneInString(text[:prev+1])
				if !pyIsSpace(r) {
					break
				}
				prev -= size
			}
			if prev < 0 || (text[prev] != '"' && text[prev] != '\'') {
				name = `"` + name + `"`
			}
		}
		b.WriteString(text[pos:sp.start])
		b.WriteString(name)
		pos = sp.end
		if !placedIdx[uIdx] {
			placedIdx[uIdx] = true
			placed = append(placed, upload)
		}
	}
	b.WriteString(text[pos:])
	return b.String(), placed
}

func UnmatchedDownloadURLs(text string, uploads []Upload, baseURL string) []string {
	m := masked(text)
	known := make(map[string]bool, len(uploads))
	for _, u := range uploads {
		known[u.LongName] = true
	}
	var names []string
	seen := map[string]bool{}
	recordRaw := func(rawURL string) {
		u, err := url.Parse(html.UnescapeString(rawURL))
		if err != nil {
			return
		}
		q := u.Query()
		f := firstNonEmptyQueryParam(q, "f")
		if f == "" || known[f] {
			return
		}
		name := firstNonEmptyQueryParam(q, "name")
		if name == "" {
			if slash := strings.LastIndexByte(f, '/'); slash >= 0 {
				name = f[slash+1:]
			} else {
				name = f
			}
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, ref := range extractWithMask(text, m) {
		sp := destinationSpan(text, ref)
		if sp.end <= sp.start {
			continue
		}
		rawURL := text[sp.start:sp.end]
		if kind, _, _, ok := CanonicalServerTarget(rawURL, baseURL); ok && kind == "upload" {
			recordRaw(rawURL)
		}
	}
	for _, sp := range findDownloadURLSpans(m, baseURL) {
		recordRaw(text[sp.start:sp.end])
	}
	return names
}

func CanonicalOriginKey(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + host + ":" + port
}

func SameServerRelPath(u *url.URL, baseURL string) (string, bool) {
	if u == nil {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	if trimmedBase == "" {
		if u.Scheme != "" || u.Host != "" || strings.HasPrefix(u.Path, "/") {
			return "", false
		}
		cleaned := path.Clean("/" + u.Path)
		if strings.HasPrefix(u.Path, "..") || strings.Contains(u.Path, "/..") {
			return "", false
		}
		return strings.TrimPrefix(cleaned, "/"), true
	}
	bu, err := url.Parse(trimmedBase)
	if err != nil || bu.Scheme == "" || bu.Host == "" {
		return "", false
	}
	prefix := strings.TrimRight(bu.Path, "/") + "/"
	baseDir := *bu
	baseDir.Path = prefix
	baseDir.RawPath = ""
	baseDir.RawQuery = ""
	baseDir.Fragment = ""
	baseDir.RawFragment = ""
	resolved := baseDir.ResolveReference(u)
	if CanonicalOriginKey(resolved) != CanonicalOriginKey(bu) {
		return "", false
	}
	if !strings.HasPrefix(resolved.Path, prefix) {
		return "", false
	}
	return resolved.Path[len(prefix):], true
}

func isAllDigitsASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func CanonicalServerTarget(rawURL, baseURL string) (string, string, string, bool) {
	trimmed := trimPySpace(html.UnescapeString(rawURL))
	if trimmed == "" {
		return "", "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", "", false
	}
	relPath, ok := SameServerRelPath(u, baseURL)
	if !ok {
		return "", "", "", false
	}
	frag := ""
	if ef := u.EscapedFragment(); ef != "" {
		frag = "#" + ef
	}
	switch relPath {
	case "app/download.php":
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return "", "", "", false
		}
		f := firstNonEmptyQueryParam(q, "f")
		if f == "" {
			return "", "", "", false
		}
		return "upload", f, frag, true
	case "experiments.php", "database.php":
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return "", "", "", false
		}
		if firstNonEmptyQueryParam(q, "mode") != "view" {
			return "", "", "", false
		}
		id := firstNonEmptyQueryParam(q, "id")
		if !isAllDigitsASCII(id) || id == "0" {
			return "", "", "", false
		}
		ent := "experiments"
		if relPath == "database.php" {
			ent = "items"
		}
		return "entity", ent + "/" + id, frag, true
	default:
		return "", "", "", false
	}
}

func UnwrapWrittenDest(written, family string) string {
	return unwrapWrittenDest(written, family)
}

func unwrapWrittenDest(written, family string) string {
	s := trimPySpace(written)
	if family == "html" {
		if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
			s = s[1 : len(s)-1]
		}
		return html.UnescapeString(s)
	}
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		return s[1 : len(s)-1]
	}
	return unescapeMarkdownDestination(s)
}

func FormatDestForRef(rawPath string, ref Reference, text string) string {
	return formatDestForRef(rawPath, ref, text)
}

func formatDestForRef(rawPath string, ref Reference, text string) string {
	switch ref.Kind {
	case "html":
		out := html.EscapeString(rawPath)
		prev := ref.Start - 1
		for prev >= 0 {
			r, size := utf8.DecodeLastRuneInString(text[:prev+1])
			if !pyIsSpace(r) {
				break
			}
			prev -= size
		}
		if prev < 0 || (text[prev] != '"' && text[prev] != '\'') {
			out = `"` + out + `"`
		}
		return out
	case "angle":
		return "<" + rawPath + ">"
	default:
		if hasUnsafeMarkdownNameChar(rawPath) {
			return "<" + rawPath + ">"
		}
		return rawPath
	}
}

func Relink(text string, docLinks map[string]map[string]string) string {
	return RelinkTargets(text, docLinks, "", nil)
}

func RelinkTargets(text string, docLinks map[string]map[string]string, baseURL string, allow func(kind, target, rawLocalPath string) bool) string {
	if len(docLinks) == 0 {
		return text
	}
	exactTargets := map[string]map[string]string{}
	baseTargets := map[string]map[string]string{}
	for sent, fams := range docLinks {
		kind, target, frag, ok := CanonicalServerTarget(sent, baseURL)
		if !ok {
			continue
		}
		ek := kind + "|" + target + "|" + frag
		if exactTargets[ek] == nil {
			exactTargets[ek] = map[string]string{}
		}
		for fam, w := range fams {
			exactTargets[ek][fam] = w
		}
		if frag == "" {
			bk := kind + "|" + target
			if baseTargets[bk] == nil {
				baseTargets[bk] = map[string]string{}
			}
			for fam, w := range fams {
				baseTargets[bk][fam] = w
			}
		}
	}

	pick := func(fams map[string]string, wantFamily string, ref Reference, extraFrag string) (string, string, bool) {
		if len(fams) == 0 {
			return "", "", false
		}
		if w, ok := fams[wantFamily]; ok && extraFrag == "" {
			raw := unwrapWrittenDest(w, wantFamily)
			if ref.Kind == "angle" && !strings.HasPrefix(w, "<") {
				return formatDestForRef(raw, ref, text), raw, true
			}
			return w, raw, true
		}
		var srcFam, srcWritten string
		if w, ok := fams["markdown"]; ok {
			srcFam, srcWritten = "markdown", w
		} else if w, ok := fams["html"]; ok {
			srcFam, srcWritten = "html", w
		} else {
			for k, w := range fams {
				srcFam, srcWritten = k, w
				break
			}
		}
		raw := unwrapWrittenDest(srcWritten, srcFam)
		fullRaw := raw
		if extraFrag != "" && !strings.Contains(raw, "#") {
			fullRaw += extraFrag
		}
		return formatDestForRef(fullRaw, ref, text), raw, true
	}

	var b strings.Builder
	pos := 0
	for _, ref := range Extract(text) {
		if ref.Start < pos {
			continue
		}
		family := "markdown"
		if ref.Kind == "html" {
			family = "html"
		}
		if kind, target, frag, ok := CanonicalServerTarget(ref.Path, baseURL); ok {
			ek := kind + "|" + target + "|" + frag
			var replacement, rawPath string
			matched := false
			if fams, hasExact := exactTargets[ek]; hasExact {
				replacement, rawPath, matched = pick(fams, family, ref, "")
			} else if kind == "entity" && frag != "" {
				if fams, hasBase := baseTargets[kind+"|"+target]; hasBase {
					replacement, rawPath, matched = pick(fams, family, ref, frag)
				}
			}
			if matched {
				if allow != nil {
					diskPath, _, _ := strings.Cut(rawPath, "#")
					if !allow(kind, target, diskPath) {
						continue
					}
				}
				b.WriteString(text[pos:ref.Start])
				b.WriteString(replacement)
				pos = ref.End
				continue
			}
		}
		byFamily := docLinks[html.UnescapeString(ref.Path)]
		if written, ok := byFamily[family]; ok {
			b.WriteString(text[pos:ref.Start])
			b.WriteString(written)
			pos = ref.End
		}
	}
	b.WriteString(text[pos:])
	return b.String()
}

func AbsoluteLinks(text, baseURL string) string {
	root := strings.TrimRight(baseURL, "/") + "/"
	var b strings.Builder
	pos := 0
	for _, ref := range Extract(text) {
		if strings.HasPrefix(ref.Path, "experiments.php?") || strings.HasPrefix(ref.Path, "database.php?") {
			start := destinationSpan(text, ref).start
			b.WriteString(text[pos:start])
			b.WriteString(root)
			pos = start
		}
	}
	b.WriteString(text[pos:])
	return b.String()
}

func NameUploads(uploads []Upload) []Upload {
	out := make([]Upload, len(uploads))
	copy(out, uploads)
	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return out[order[i]].ID < out[order[j]].ID
	})
	taken := map[string]bool{}
	for _, idx := range order {
		realName := out[idx].RealName
		if realName == "" {
			realName = "attachment"
		}
		name := SafeName(realName)
		for taken[Fold(name)] {
			ext := filepath.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			if stem == "" || strings.Trim(stem, ".") == "" {
				stem, ext = name, ""
			}
			name = fmt.Sprintf("%s-%d%s", stem, out[idx].ID, ext)
		}
		taken[Fold(name)] = true
		out[idx].ElportName = name
	}
	return out
}

func UploadName(upload Upload) string {
	if upload.ElportName != "" {
		return upload.ElportName
	}
	if upload.RealName == "" {
		return "attachment"
	}
	return SafeName(upload.RealName)
}

func SafeName(name string) string {
	return SafeNameForPlatform(name, runtime.GOOS == "windows")
}

func SafeNameForPlatform(name string, isWindows bool) string {
	slash := strings.ReplaceAll(name, "\\", "/")
	if isWindows && len(slash) >= 2 && isASCIIAlpha(slash[0]) && slash[1] == ':' {
		slash = slash[2:]
	}
	slash = strings.TrimRight(slash, "/")
	base := slash
	if idx := strings.LastIndexByte(slash, '/'); idx >= 0 {
		base = slash[idx+1:]
	}
	cleaned := trimPySpace(strings.TrimLeft(base, "~"))
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "attachment"
	}
	var b strings.Builder
	for i, r := range cleaned {
		if (i == 0 && r == '#') || r == '<' || r == '>' || r == ':' || r == '?' || r == '`' || (r >= 0 && r <= 0x1f) {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	cleaned = b.String()
	if isWindows {
		var wb strings.Builder
		for _, r := range cleaned {
			if r == '"' || r == '|' || r == '*' {
				wb.WriteByte('_')
			} else {
				wb.WriteRune(r)
			}
		}
		cleaned = strings.TrimRight(wb.String(), ". ")
		stem := cleaned
		if dot := strings.IndexByte(stem, '.'); dot >= 0 {
			stem = stem[:dot]
		}
		if windowsReserved[strings.ToUpper(stem)] {
			cleaned = "_" + cleaned
		}
	}
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "attachment"
	}
	return cleaned
}

func appendReadableData(out *[]string, preDepth int, data string) {
	if preDepth == 0 && trimPySpace(data) == "" && strings.Contains(data, "\n") {
		if len(*out) > 0 && strings.HasSuffix((*out)[len(*out)-1], "\n") {
			data = ""
		} else {
			data = "\n"
		}
	}
	*out = append(*out, data)
}

func emitReadableText(out *[]string, preDepth int, raw string) {
	pos := 0
	for pos < len(raw) {
		amp := strings.IndexByte(raw[pos:], '&')
		if amp < 0 {
			appendReadableData(out, preDepth, raw[pos:])
			return
		}
		start := pos + amp
		end := start + 1
		if end < len(raw) && raw[end] == '#' {
			end++
			if end < len(raw) && (raw[end] == 'x' || raw[end] == 'X') {
				end++
				dStart := end
				for end < len(raw) && ((raw[end] >= '0' && raw[end] <= '9') || (raw[end] >= 'a' && raw[end] <= 'f') || (raw[end] >= 'A' && raw[end] <= 'F')) {
					end++
				}
				if end > dStart && end < len(raw) && raw[end] == ';' {
					if start > pos {
						appendReadableData(out, preDepth, raw[pos:start])
					}
					*out = append(*out, raw[start:end+1])
					pos = end + 1
					continue
				}
			} else {
				dStart := end
				for end < len(raw) && raw[end] >= '0' && raw[end] <= '9' {
					end++
				}
				if end > dStart && end < len(raw) && raw[end] == ';' {
					if start > pos {
						appendReadableData(out, preDepth, raw[pos:start])
					}
					*out = append(*out, raw[start:end+1])
					pos = end + 1
					continue
				}
			}
		} else {
			nStart := end
			for end < len(raw) && (isASCIIAlpha(raw[end]) || (raw[end] >= '0' && raw[end] <= '9')) {
				end++
			}
			if end > nStart && end < len(raw) && raw[end] == ';' {
				if start > pos {
					appendReadableData(out, preDepth, raw[pos:start])
				}
				*out = append(*out, raw[start:end+1])
				pos = end + 1
				continue
			}
		}
		appendReadableData(out, preDepth, raw[pos:start+1])
		pos = start + 1
	}
}

func ReadableHTML(text string) string {
	z := xnethtml.NewTokenizer(strings.NewReader(text))
	var out []string
	preDepth := 0
	for {
		tt := z.Next()
		if tt == xnethtml.ErrorToken {
			break
		}
		switch tt {
		case xnethtml.StartTagToken, xnethtml.SelfClosingTagToken:
			nameBytes, hasAttr := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "pre" {
				preDepth++
			}
			var kept strings.Builder
			for hasAttr {
				var kBytes, vBytes []byte
				kBytes, vBytes, hasAttr = z.TagAttr()
				k := strings.ToLower(string(kBytes))
				v := string(vBytes)
				if (keptHTMLAttributes[k] || (tag == "pre" && k == "class")) && v != "" {
					fmt.Fprintf(&kept, ` %s="%s"`, k, html.EscapeString(v))
				}
			}
			if tag != "span" {
				out = append(out, "<"+tag+kept.String()+">")
			}
		case xnethtml.EndTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "pre" && preDepth > 0 {
				preDepth--
			}
			if tag != "span" {
				out = append(out, "</"+tag+">")
			}
		case xnethtml.TextToken:
			emitReadableText(&out, preDepth, string(z.Raw()))
		case xnethtml.CommentToken, xnethtml.DoctypeToken:
		}
	}
	return strings.Join(out, "")
}
