package render

import (
	"html"
	"net/url"
	"path"
	"sort"
	"strings"

	xnethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/youthesame/elport/internal/transclude"
)

var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"details": true, "div": true, "dl": true, "dt": true, "dd": true,
	"figcaption": true, "figure": true, "footer": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "header": true, "hr": true,
	"li": true, "main": true, "nav": true, "ol": true, "p": true, "pre": true,
	"section": true, "summary": true, "table": true, "tbody": true, "td": true,
	"tfoot": true, "th": true, "thead": true, "tr": true, "ul": true,
}

var tableStructureTags = map[string]bool{
	"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "colgroup": true,
}

var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"param": true, "source": true, "track": true, "wbr": true,
}

var preformattedTags = map[string]bool{
	"pre": true, "code": true, "textarea": true, "script": true, "style": true,
}

var booleanAttrs = map[string]bool{
	"checked": true, "disabled": true, "hidden": true, "ismap": true,
	"multiple": true, "novalidate": true, "open": true, "readonly": true,
	"required": true, "reversed": true, "selected": true,
}

type textSpan struct {
	start int
	end   int
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isBackslashEscaped(s string, pos int) bool {
	count := 0
	for i := pos - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func advanceTeXEscape(s string, pos int) int {
	if pos+1 >= len(s) {
		return pos + 1
	}
	if isASCIIAlpha(s[pos+1]) {
		j := pos + 1
		for j < len(s) && isASCIIAlpha(s[j]) {
			j++
		}
		return j
	}
	return pos + 2
}

func hasBlankLineBetween(s string, start, end int) bool {
	blank := false
	for i := start; i < end; i++ {
		switch s[i] {
		case '\n':
			if blank {
				return true
			}
			blank = true
		case ' ', '\t', '\r':
		default:
			blank = false
		}
	}
	return false
}

func findPlainMathEnd(s string, start int, closeSeq string, allowBlankLine bool) int {
	braces := 0
	i := start
	for i < len(s) {
		if braces == 0 && strings.HasPrefix(s[i:], closeSeq) && !isBackslashEscaped(s, i) {
			if closeSeq == "$" && i == start {
				return -1
			}
			if !allowBlankLine && hasBlankLineBetween(s, start, i) {
				return -1
			}
			return i
		}
		ch := s[i]
		if ch == '\\' {
			i = advanceTeXEscape(s, i)
			continue
		}
		if ch == '{' {
			braces++
		} else if ch == '}' && braces > 0 {
			braces--
		}
		i++
	}
	return -1
}

func scanPlainMath(s string) []textSpan {
	if !strings.ContainsAny(s, `$(\`) {
		return nil
	}
	var spans []textSpan
	pos := 0
	for pos < len(s) {
		if s[pos] == '\\' && pos+1 < len(s) && !isBackslashEscaped(s, pos) {
			switch s[pos+1] {
			case '$':
				pos += 2
				continue
			case '[':
				if closeIdx := findPlainMathEnd(s, pos+2, `\]`, true); closeIdx >= 0 {
					spans = append(spans, textSpan{start: pos, end: closeIdx + 2})
					pos = closeIdx + 2
					continue
				}
				pos += 2
				continue
			case '(':
				if closeIdx := findPlainMathEnd(s, pos+2, `\)`, false); closeIdx >= 0 {
					spans = append(spans, textSpan{start: pos, end: closeIdx + 2})
					pos = closeIdx + 2
					continue
				}
				pos += 2
				continue
			}
		}
		if s[pos] == '$' && !isBackslashEscaped(s, pos) {
			if pos+1 < len(s) && s[pos+1] == '$' {
				if closeIdx := findPlainMathEnd(s, pos+2, "$$", true); closeIdx >= 0 {
					spans = append(spans, textSpan{start: pos, end: closeIdx + 2})
					pos = closeIdx + 2
					continue
				}
				pos += 2
				continue
			}
			if closeIdx := findPlainMathEnd(s, pos+1, "$", false); closeIdx >= 0 {
				spans = append(spans, textSpan{start: pos, end: closeIdx + 1})
				pos = closeIdx + 1
				continue
			}
		}
		pos++
	}
	return spans
}

func hasWhiteSpacePre(attrs []xnethtml.Attribute) bool {
	for _, a := range attrs {
		if strings.ToLower(a.Key) != "style" {
			continue
		}
		for _, decl := range strings.Split(a.Val, ";") {
			k, v, ok := strings.Cut(decl, ":")
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(k), "white-space") {
				val := strings.ToLower(strings.TrimSpace(v))
				if strings.HasPrefix(val, "pre") {
					return true
				}
			}
		}
	}
	return false
}

func normalizeStyleAttr(val string) string {
	var parts []string
	for _, decl := range strings.Split(val, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		k, v, ok := strings.Cut(decl, ":")
		if !ok {
			parts = append(parts, collapseSpaces(decl))
			continue
		}
		parts = append(parts, strings.ToLower(strings.TrimSpace(k))+":"+collapseSpaces(strings.TrimSpace(v)))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ";") + ";"
}

func collapseSpaces(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return b.String()
}

func collapseSpacesPreservingMath(s string, trimLeft, trimRight bool) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	spans := scanPlainMath(norm)
	if len(spans) == 0 {
		out := collapseSpaces(norm)
		if trimLeft {
			out = strings.TrimLeft(out, " ")
		}
		if trimRight {
			out = strings.TrimRight(out, " ")
		}
		return out
	}
	var b strings.Builder
	pos := 0
	for i, sp := range spans {
		seg := collapseSpaces(norm[pos:sp.start])
		if i == 0 && trimLeft {
			seg = strings.TrimLeft(seg, " ")
		}
		b.WriteString(seg)
		b.WriteString(norm[sp.start:sp.end])
		pos = sp.end
	}
	tail := collapseSpaces(norm[pos:])
	if trimRight {
		tail = strings.TrimRight(tail, " ")
	}
	b.WriteString(tail)
	return b.String()
}

func canonicalDownloadQuery(rawQuery string) string {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	var parts []string
	emitted := map[string]bool{}
	for _, key := range []string{"f", "name", "storage"} {
		vals, ok := q[key]
		if !ok {
			continue
		}
		emitted[key] = true
		for _, v := range vals {
			parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(v))
		}
	}
	var rest []string
	for k := range q {
		if !emitted[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		for _, v := range q[k] {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func canonicalizeSameHostURL(rawVal, baseURL string) string {
	trimmed := strings.TrimSpace(rawVal)
	u, err := url.Parse(trimmed)
	if err != nil {
		return rawVal
	}
	relPath, ok := transclude.SameServerRelPath(u, baseURL)
	if !ok {
		return rawVal
	}
	frag := ""
	if ef := u.EscapedFragment(); ef != "" {
		frag = "#" + ef
	}
	switch relPath {
	case "app/download.php":
		if u.RawQuery == "" {
			return "app/download.php" + frag
		}
		return "app/download.php?" + canonicalDownloadQuery(u.RawQuery) + frag
	case "experiments.php", "database.php":
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return relPath + "?" + u.RawQuery + frag
		}
		if len(q) == 0 {
			return relPath + frag
		}
		return relPath + "?" + q.Encode() + frag
	default:
		return rawVal
	}
}

func normalizeRelAttr(val string) string {
	fields := strings.Fields(val)
	var kept []string
	seen := map[string]bool{}
	for _, tok := range fields {
		low := strings.ToLower(tok)
		if low == "noopener" || low == "noreferrer" {
			continue
		}
		if !seen[low] {
			seen[low] = true
			kept = append(kept, low)
		}
	}
	sort.Strings(kept)
	return strings.Join(kept, " ")
}

func canonicalTagName(tag string) string {
	switch tag {
	case "b":
		return "strong"
	case "i":
		return "em"
	case "del":
		return "s"
	default:
		return tag
	}
}

func writeAttrsWithBase(b *strings.Builder, tag string, attrs []xnethtml.Attribute, baseURL string) {
	if len(attrs) == 0 {
		return
	}
	type kv struct {
		key  string
		val  string
		flag bool
	}
	kept := make([]kv, 0, len(attrs))
	for _, a := range attrs {
		k := strings.ToLower(a.Key)
		v := a.Val
		if tag == "img" && k == "alt" {
			continue
		}
		if tag == "a" && k == "target" && strings.EqualFold(strings.TrimSpace(v), "_blank") {
			continue
		}
		if tag == "a" && k == "rel" {
			v = normalizeRelAttr(v)
			if v == "" {
				continue
			}
		}
		if k == "href" || k == "src" {
			v = canonicalizeSameHostURL(v, baseURL)
		}
		if k == "style" {
			v = normalizeStyleAttr(v)
			if v == "" {
				continue
			}
		}
		if booleanAttrs[k] && (v == "" || strings.EqualFold(v, k)) {
			kept = append(kept, kv{key: k, flag: true})
			continue
		}
		kept = append(kept, kv{key: k, val: v})
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].key != kept[j].key {
			return kept[i].key < kept[j].key
		}
		return kept[i].val < kept[j].val
	})
	for _, item := range kept {
		b.WriteByte(' ')
		b.WriteString(item.key)
		if !item.flag {
			b.WriteString(`="`)
			b.WriteString(html.EscapeString(item.val))
			b.WriteByte('"')
		}
	}
}

func isElementTag(n *xnethtml.Node, tag string) bool {
	return n != nil && n.Type == xnethtml.ElementNode && strings.EqualFold(n.Data, tag)
}

func renderCanonNode(b *strings.Builder, n *xnethtml.Node, preDepth int, parentTag string, baseURL string) {
	parentIsBlock := parentTag == "" || blockTags[parentTag]
	switch n.Type {
	case xnethtml.CommentNode:
		return
	case xnethtml.TextNode:
		if preDepth > 0 {
			norm := strings.ReplaceAll(strings.ReplaceAll(n.Data, "\r\n", "\n"), "\r", "\n")
			b.WriteString(html.EscapeString(norm))
			return
		}
		if tableStructureTags[parentTag] && strings.TrimSpace(n.Data) == "" {
			return
		}
		data := n.Data
		if isElementTag(n.PrevSibling, "br") {
			if strings.HasPrefix(data, "\r\n") {
				data = data[2:]
			} else if strings.HasPrefix(data, "\n") {
				data = data[1:]
			}
		}
		prevBlock := (n.PrevSibling == nil && parentIsBlock) || (n.PrevSibling != nil && n.PrevSibling.Type == xnethtml.ElementNode && blockTags[strings.ToLower(n.PrevSibling.Data)])
		nextBlock := (n.NextSibling == nil && parentIsBlock) || (n.NextSibling != nil && n.NextSibling.Type == xnethtml.ElementNode && blockTags[strings.ToLower(n.NextSibling.Data)])
		collapsed := collapseSpacesPreservingMath(data, prevBlock, nextBlock)
		if collapsed == " " && (prevBlock || nextBlock) {
			return
		}
		if collapsed != "" {
			b.WriteString(html.EscapeString(collapsed))
		}
	case xnethtml.ElementNode:
		rawTag := strings.ToLower(n.Data)
		if (rawTag == "thead" || rawTag == "tbody" || rawTag == "tfoot") && len(n.Attr) == 0 {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				renderCanonNode(b, c, preDepth, rawTag, baseURL)
			}
			return
		}
		tag := canonicalTagName(rawTag)
		isBlock := blockTags[tag]
		if isBlock && preDepth == 0 && b.Len() > 0 && b.String()[b.Len()-1] != '\n' {
			b.WriteByte('\n')
		}
		b.WriteByte('<')
		b.WriteString(tag)
		writeAttrsWithBase(b, tag, n.Attr, baseURL)
		b.WriteByte('>')
		if voidTags[tag] {
			if isBlock && preDepth == 0 {
				b.WriteByte('\n')
			}
			return
		}
		nextPre := preDepth
		if preformattedTags[tag] || hasWhiteSpacePre(n.Attr) {
			nextPre++
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderCanonNode(b, c, nextPre, tag, baseURL)
		}
		b.WriteString("</")
		b.WriteString(tag)
		b.WriteByte('>')
		if isBlock && preDepth == 0 {
			b.WriteByte('\n')
		}
	}
}

func isTopLevelBlockNode(n *xnethtml.Node) bool {
	if n == nil {
		return false
	}
	if n.Type == xnethtml.ElementNode {
		return blockTags[strings.ToLower(n.Data)]
	}
	return false
}

func stripCommentsAndMergeText(parent *xnethtml.Node) {
	if parent == nil {
		return
	}
	for c := parent.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == xnethtml.CommentNode {
			parent.RemoveChild(c)
			c = next
			continue
		}
		if c.Type == xnethtml.ElementNode {
			stripCommentsAndMergeText(c)
		}
		c = next
	}
	for c := parent.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == xnethtml.TextNode && next != nil && next.Type == xnethtml.TextNode {
			c.Data += next.Data
			parent.RemoveChild(next)
			continue
		}
		c = next
	}
}

func CanonHTMLWithBase(src, baseURL string) string {
	ctx := &xnethtml.Node{
		Type:     xnethtml.ElementNode,
		DataAtom: atom.Body,
		Data:     "body",
	}
	nodes, err := xnethtml.ParseFragment(strings.NewReader(src), ctx)
	if err != nil {
		return src
	}
	root := &xnethtml.Node{Type: xnethtml.ElementNode, DataAtom: atom.Body, Data: "body"}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	stripCommentsAndMergeText(root)
	nodes = nodes[:0]
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		nodes = append(nodes, c)
	}
	var b strings.Builder
	var inlineRun []*xnethtml.Node
	flushInline := func() {
		if len(inlineRun) == 0 {
			return
		}
		var ib strings.Builder
		for i, in := range inlineRun {
			if i == 0 && in.Type == xnethtml.TextNode && strings.TrimSpace(in.Data) == "" {
				continue
			}
			renderCanonNode(&ib, in, 0, "p", baseURL)
		}
		inner := strings.TrimSpace(ib.String())
		if inner != "" {
			if b.Len() > 0 && b.String()[b.Len()-1] != '\n' {
				b.WriteByte('\n')
			}
			b.WriteString("<p>")
			b.WriteString(inner)
			b.WriteString("</p>\n")
		}
		inlineRun = inlineRun[:0]
	}
	for _, n := range nodes {
		if n.Type == xnethtml.CommentNode {
			continue
		}
		if isTopLevelBlockNode(n) {
			flushInline()
			renderCanonNode(&b, n, 0, "", baseURL)
		} else {
			if len(inlineRun) == 0 && n.Type == xnethtml.TextNode && strings.TrimSpace(n.Data) == "" {
				continue
			}
			inlineRun = append(inlineRun, n)
		}
	}
	flushInline()
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func CanonHTML(src string) string {
	return CanonHTMLWithBase(src, "")
}

func EquivHTML(a, b, baseURL string) bool {
	return CanonHTMLWithBase(a, baseURL) == CanonHTMLWithBase(b, baseURL)
}

type imgAltInfo struct {
	rawSrc string
	alt    string
}

func walkHTMLCommentsAndImgs(n *xnethtml.Node, hasComment *bool, imgs *[]imgAltInfo) {
	if n == nil {
		return
	}
	switch n.Type {
	case xnethtml.CommentNode:
		*hasComment = true
	case xnethtml.ElementNode:
		if strings.EqualFold(n.Data, "img") {
			var info imgAltInfo
			for _, a := range n.Attr {
				switch strings.ToLower(a.Key) {
				case "src":
					info.rawSrc = a.Val
				case "alt":
					info.alt = a.Val
				}
			}
			*imgs = append(*imgs, info)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkHTMLCommentsAndImgs(c, hasComment, imgs)
	}
}

func parseCommentsAndImgs(src string) (bool, []imgAltInfo) {
	ctx := &xnethtml.Node{
		Type:     xnethtml.ElementNode,
		DataAtom: atom.Body,
		Data:     "body",
	}
	nodes, err := xnethtml.ParseFragment(strings.NewReader(src), ctx)
	if err != nil {
		return strings.Contains(src, "<!--"), nil
	}
	hasComment := false
	var imgs []imgAltInfo
	for _, n := range nodes {
		walkHTMLCommentsAndImgs(n, &hasComment, &imgs)
	}
	return hasComment, imgs
}

func hasHTMLComment(src string) bool {
	hasComment, _ := parseCommentsAndImgs(src)
	return hasComment
}

func isTrivialImgAlt(alt, rawSrc, baseURL string) bool {
	trimmedSrc := strings.TrimSpace(rawSrc)
	if alt == trimmedSrc || alt == canonicalizeSameHostURL(rawSrc, baseURL) {
		return true
	}
	u, err := url.Parse(trimmedSrc)
	if err != nil || u == nil {
		return false
	}
	if name := strings.TrimSpace(u.Query().Get("name")); name != "" && alt == name {
		return true
	}
	if base := path.Base(u.Path); base != "" && base != "." && base != "/" && alt == base {
		return true
	}
	return false
}

func HasLocalLoss(localHTML, remoteBaseHTML, baseURL string) bool {
	hasComment, localImgs := parseCommentsAndImgs(localHTML)
	if hasComment {
		return true
	}
	if !EquivHTML(localHTML, remoteBaseHTML, baseURL) {
		return true
	}
	if len(localImgs) == 0 {
		return false
	}
	_, remoteImgs := parseCommentsAndImgs(remoteBaseHTML)
	if len(localImgs) != len(remoteImgs) {
		return true
	}
	for i := range localImgs {
		la := strings.TrimSpace(localImgs[i].alt)
		if la == "" {
			continue
		}
		ra := strings.TrimSpace(remoteImgs[i].alt)
		if la != ra && !isTrivialImgAlt(la, localImgs[i].rawSrc, baseURL) {
			return true
		}
	}
	return false
}
