package render

import (
	"bytes"
	"errors"
	"html"
	"strconv"
	"strings"

	xnethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type inlineMode int

const (
	inlinePureMD inlineMode = iota
	inlineHybridMD
	inlineAllHTML
)

type topBlock struct {
	nodes []*xnethtml.Node
	html  string
	canon string
}

func parseFragmentNodes(src string) ([]*xnethtml.Node, error) {
	ctx := &xnethtml.Node{
		Type:     xnethtml.ElementNode,
		DataAtom: atom.Body,
		Data:     "body",
	}
	return xnethtml.ParseFragment(strings.NewReader(src), ctx)
}

func renderNodeRawHTML(n *xnethtml.Node) (string, error) {
	var buf bytes.Buffer
	if err := xnethtml.Render(&buf, n); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func renderNodesRawHTML(nodes []*xnethtml.Node) (string, error) {
	var buf bytes.Buffer
	for _, n := range nodes {
		if err := xnethtml.Render(&buf, n); err != nil {
			return "", err
		}
	}
	return buf.String(), nil
}

func splitTopBlocks(src, baseURL string) ([]topBlock, error) {
	nodes, err := parseFragmentNodes(src)
	if err != nil {
		return nil, err
	}
	var blocks []topBlock
	var inlineBuf []*xnethtml.Node
	flushInline := func() error {
		if len(inlineBuf) == 0 {
			return nil
		}
		raw, err := renderNodesRawHTML(inlineBuf)
		if err != nil {
			return err
		}
		canon := CanonHTMLWithBase(raw, baseURL)
		if strings.TrimSpace(canon) != "" {
			cp := make([]*xnethtml.Node, len(inlineBuf))
			copy(cp, inlineBuf)
			blocks = append(blocks, topBlock{nodes: cp, html: raw, canon: canon})
		}
		inlineBuf = inlineBuf[:0]
		return nil
	}
	for _, n := range nodes {
		switch n.Type {
		case xnethtml.CommentNode:
			continue
		case xnethtml.TextNode:
			if strings.TrimSpace(n.Data) == "" && len(inlineBuf) == 0 {
				continue
			}
			inlineBuf = append(inlineBuf, n)
		case xnethtml.ElementNode:
			tag := strings.ToLower(n.Data)
			if blockTags[tag] {
				if err := flushInline(); err != nil {
					return nil, err
				}
				raw, err := renderNodeRawHTML(n)
				if err != nil {
					return nil, err
				}
				canon := CanonHTMLWithBase(raw, baseURL)
				if strings.TrimSpace(canon) != "" {
					blocks = append(blocks, topBlock{nodes: []*xnethtml.Node{n}, html: raw, canon: canon})
				}
			} else {
				inlineBuf = append(inlineBuf, n)
			}
		}
	}
	if err := flushInline(); err != nil {
		return nil, err
	}
	return blocks, nil
}

func hasNoSignificantAttrs(n *xnethtml.Node) bool {
	return len(n.Attr) == 0
}

func isIgnorableAnchorAttr(a xnethtml.Attribute) bool {
	k := strings.ToLower(a.Key)
	if k == "href" {
		return true
	}
	if k == "target" && strings.EqualFold(strings.TrimSpace(a.Val), "_blank") {
		return true
	}
	if k == "rel" && normalizeRelAttr(a.Val) == "" {
		return true
	}
	return false
}

func isPlainAnchor(n *xnethtml.Node) (string, bool) {
	href := ""
	hasHref := false
	for _, a := range n.Attr {
		if !isIgnorableAnchorAttr(a) {
			return "", false
		}
		if strings.EqualFold(a.Key, "href") {
			href = a.Val
			hasHref = true
		}
	}
	if !hasHref || href == "" {
		return "", false
	}
	return href, true
}

func isPlainImg(n *xnethtml.Node) (string, string, bool) {
	src := ""
	alt := ""
	hasSrc := false
	for _, a := range n.Attr {
		k := strings.ToLower(a.Key)
		switch k {
		case "src":
			src = a.Val
			hasSrc = true
		case "alt":
			alt = a.Val
		default:
			return "", "", false
		}
	}
	if !hasSrc || src == "" {
		return "", "", false
	}
	return src, alt, true
}

func formatMDLinkDest(dest string) string {
	needsAngle := false
	for _, r := range dest {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '(' || r == ')' || r == '<' || r == '>' {
			needsAngle = true
			break
		}
	}
	if needsAngle {
		if strings.ContainsAny(dest, "<>\n\r") {
			return dest
		}
		return "<" + dest + ">"
	}
	return dest
}

func escapeMDTextChunk(s string, inTable bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '\\':
			if i+1 < len(s) && s[i+1] == '$' {
				b.WriteString(`\$`)
				i++
			} else {
				b.WriteString(`\\`)
			}
		case '`', '*', '_', '~', '[', ']', '<', '>':
			b.WriteByte('\\')
			b.WriteByte(ch)
		case ':':
			if i+2 < len(s) && s[i+1] == '/' && s[i+2] == '/' {
				b.WriteString(`\:`)
			} else {
				b.WriteByte(':')
			}
		case '|':
			if inTable {
				b.WriteString(`\|`)
			} else {
				b.WriteByte('|')
			}
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func escapeMDTextPreservingMath(s string, trimLeft, trimRight, inTable bool) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	spans := scanPlainMath(norm)
	if len(spans) == 0 {
		c := collapseSpaces(norm)
		if trimLeft {
			c = strings.TrimLeft(c, " ")
		}
		if trimRight {
			c = strings.TrimRight(c, " ")
		}
		return escapeMDTextChunk(c, inTable)
	}
	var b strings.Builder
	pos := 0
	for i, sp := range spans {
		seg := collapseSpaces(norm[pos:sp.start])
		if i == 0 && trimLeft {
			seg = strings.TrimLeft(seg, " ")
		}
		b.WriteString(escapeMDTextChunk(seg, inTable))
		mathText := norm[sp.start:sp.end]
		if inTable {
			mathText = strings.ReplaceAll(mathText, "|", `\|`)
		}
		b.WriteString(mathText)
		pos = sp.end
	}
	tail := collapseSpaces(norm[pos:])
	if trimRight {
		tail = strings.TrimRight(tail, " ")
	}
	b.WriteString(escapeMDTextChunk(tail, inTable))
	return b.String()
}

func formatInlineCode(s string) string {
	maxRun := 0
	cur := 0
	for i := range len(s) {
		if s[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	pad := ""
	if len(s) > 0 && (s[0] == '`' || s[len(s)-1] == '`' || (s[0] == ' ' && s[len(s)-1] == ' ' && strings.TrimSpace(s) != "")) {
		pad = " "
	}
	return fence + pad + s + pad + fence
}

func renderInlineRawHTMLText(s string, inTable bool) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	spans := scanPlainMath(norm)
	encodeSeg := func(seg string) string {
		var b strings.Builder
		b.Grow(len(seg))
		for i := 0; i < len(seg); i++ {
			switch seg[i] {
			case '&':
				b.WriteString("&amp;")
			case '<':
				b.WriteString("&lt;")
			case '>':
				b.WriteString("&gt;")
			case '[':
				b.WriteString("&#91;")
			case '`':
				b.WriteString("&#96;")
			case '*':
				b.WriteString("&#42;")
			case '_':
				b.WriteString("&#95;")
			case '~':
				b.WriteString("&#126;")
			case '\\':
				if i+1 < len(seg) && seg[i+1] == '$' {
					b.WriteString(`\$`)
					i++
					continue
				}
				b.WriteString("&#92;")
			case '|':
				if inTable {
					b.WriteString("&#124;")
				} else {
					b.WriteByte('|')
				}
			default:
				b.WriteByte(seg[i])
			}
		}
		return b.String()
	}
	if len(spans) == 0 {
		return encodeSeg(collapseSpaces(norm))
	}
	var b strings.Builder
	pos := 0
	for _, sp := range spans {
		b.WriteString(encodeSeg(collapseSpaces(norm[pos:sp.start])))
		b.WriteString(escapeMathHTML(norm[sp.start:sp.end]))
		pos = sp.end
	}
	b.WriteString(encodeSeg(collapseSpaces(norm[pos:])))
	return b.String()
}

func renderInlineRawHTML(n *xnethtml.Node, inTable bool) (string, bool) {
	if n.Type == xnethtml.CommentNode {
		return "", true
	}
	if n.Type == xnethtml.TextNode {
		return renderInlineRawHTMLText(n.Data, inTable), true
	}
	if n.Type != xnethtml.ElementNode {
		return "", false
	}
	tag := strings.ToLower(n.Data)
	if blockTags[tag] {
		return "", false
	}
	if tag == "i" {
		tag = "em"
	}
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(tag)
	for _, a := range n.Attr {
		k := strings.ToLower(a.Key)
		if tag == "a" && k == "target" && strings.EqualFold(strings.TrimSpace(a.Val), "_blank") {
			continue
		}
		if tag == "a" && k == "rel" && normalizeRelAttr(a.Val) == "" {
			continue
		}
		b.WriteByte(' ')
		b.WriteString(k)
		if booleanAttrs[k] && (a.Val == "" || strings.EqualFold(a.Val, k)) {
			continue
		}
		b.WriteString(`="`)
		v := html.EscapeString(a.Val)
		if inTable {
			v = strings.ReplaceAll(v, "|", "&#124;")
		}
		b.WriteString(v)
		b.WriteByte('"')
	}
	b.WriteByte('>')
	if voidTags[tag] {
		return b.String(), true
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		sub, ok := renderInlineRawHTML(c, inTable)
		if !ok {
			return "", false
		}
		b.WriteString(sub)
	}
	b.WriteString("</")
	b.WriteString(tag)
	b.WriteByte('>')
	return b.String(), true
}

func plainTextChild(n *xnethtml.Node) (string, bool) {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != xnethtml.TextNode {
			return "", false
		}
		b.WriteString(c.Data)
	}
	return b.String(), true
}

func inlineChildrenToMD(parent *xnethtml.Node, mode inlineMode, inTable bool) (string, bool) {
	var b strings.Builder
	for c := parent.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xnethtml.CommentNode {
			continue
		}
		if c.Type == xnethtml.TextNode {
			data := c.Data
			if isElementTag(c.PrevSibling, "br") {
				if strings.HasPrefix(data, "\r\n") {
					data = data[2:]
				} else if strings.HasPrefix(data, "\n") {
					data = data[1:]
				}
			}
			trimL := c.PrevSibling == nil
			trimR := c.NextSibling == nil
			b.WriteString(escapeMDTextPreservingMath(data, trimL, trimR, inTable))
			continue
		}
		if c.Type != xnethtml.ElementNode {
			return "", false
		}
		tag := strings.ToLower(c.Data)
		if blockTags[tag] {
			return "", false
		}
		switch tag {
		case "strong", "b", "em", "i", "s", "del":
			if mode != inlineAllHTML && hasNoSignificantAttrs(c) {
				delim := "**"
				if tag == "em" || tag == "i" {
					delim = "*"
				} else if tag == "s" || tag == "del" {
					delim = "~~"
				}
				inner, ok := inlineChildrenToMD(c, mode, inTable)
				if ok && inner != "" && !strings.HasPrefix(inner, " ") && !strings.HasSuffix(inner, " ") {
					b.WriteString(delim)
					b.WriteString(inner)
					b.WriteString(delim)
					continue
				}
			}
		case "code":
			if hasNoSignificantAttrs(c) {
				if txt, ok := plainTextChild(c); ok && !strings.ContainsRune(txt, '\n') {
					if !inTable || !strings.ContainsRune(txt, '|') {
						b.WriteString(formatInlineCode(txt))
						continue
					}
				}
			}
		case "a":
			if href, ok := isPlainAnchor(c); ok {
				inner, iok := inlineChildrenToMD(c, mode, inTable)
				if iok && inner != "" && (!inTable || !strings.ContainsRune(href, '|')) {
					b.WriteByte('[')
					b.WriteString(inner)
					b.WriteString("](")
					b.WriteString(formatMDLinkDest(href))
					b.WriteByte(')')
					continue
				}
			}
		case "img":
			if src, alt, ok := isPlainImg(c); ok && (!inTable || (!strings.ContainsRune(src, '|') && !strings.ContainsRune(alt, '|'))) {
				b.WriteString("![")
				b.WriteString(escapeMDTextChunk(alt, inTable))
				b.WriteString("](")
				b.WriteString(formatMDLinkDest(src))
				b.WriteByte(')')
				continue
			}
		}
		if mode == inlinePureMD {
			return "", false
		}
		raw, ok := renderInlineRawHTML(c, inTable)
		if !ok {
			return "", false
		}
		b.WriteString(raw)
	}
	return b.String(), true
}

func escapeLeadingBlockTrigger(s string) string {
	trimmed := strings.TrimLeft(s, " ")
	if trimmed == "" {
		return s
	}
	lead := s[:len(s)-len(trimmed)]
	if strings.HasPrefix(trimmed, "#") {
		return lead + `\` + trimmed
	}
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "+ ") || trimmed == "-" || trimmed == "+" {
		return lead + `\` + trimmed
	}
	if len(trimmed) >= 2 && trimmed[0] >= '0' && trimmed[0] <= '9' {
		i := 0
		for i < len(trimmed) && i < 9 && trimmed[i] >= '0' && trimmed[i] <= '9' {
			i++
		}
		if i < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') && (i+1 == len(trimmed) || trimmed[i+1] == ' ') {
			return lead + trimmed[:i] + `\` + trimmed[i:]
		}
	}
	return s
}

func extractPreCode(n *xnethtml.Node) (string, string, bool) {
	lang := ""
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, "class") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(a.Val), "language-"); ok && !strings.ContainsAny(rest, " \t\n\r`") {
				lang = rest
				continue
			}
			return "", "", false
		}
		return "", "", false
	}
	var codeNode *xnethtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xnethtml.TextNode && strings.TrimSpace(c.Data) == "" {
			continue
		}
		if c.Type == xnethtml.ElementNode && strings.EqualFold(c.Data, "code") && codeNode == nil {
			codeNode = c
			continue
		}
		return "", "", false
	}
	if codeNode == nil {
		return "", "", false
	}
	for _, a := range codeNode.Attr {
		if strings.EqualFold(a.Key, "class") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(a.Val), "language-"); ok && !strings.ContainsAny(rest, " \t\n\r`") {
				if lang == "" {
					lang = rest
				}
				continue
			}
			return "", "", false
		}
		return "", "", false
	}
	body, ok := plainTextChild(codeNode)
	if !ok {
		return "", "", false
	}
	return lang, body, true
}

func formatFencedCode(lang, body string) string {
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	fenceLen := 3
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		run := 0
		for run < len(trimmed) && trimmed[run] == '`' {
			run++
		}
		if run >= fenceLen {
			fenceLen = run + 1
		}
	}
	fence := strings.Repeat("`", fenceLen)
	return fence + lang + "\n" + body + fence
}

func tableCellAlign(n *xnethtml.Node) (string, bool) {
	align := ""
	for _, a := range n.Attr {
		k := strings.ToLower(a.Key)
		if k == "style" {
			norm := normalizeStyleAttr(a.Val)
			switch norm {
			case "":
			case "text-align:left;":
				align = "left"
			case "text-align:center;":
				align = "center"
			case "text-align:right;":
				align = "right"
			default:
				return "", false
			}
			continue
		}
		return "", false
	}
	return align, true
}

func collectTableRows(n *xnethtml.Node) ([]*xnethtml.Node, bool) {
	var rows []*xnethtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xnethtml.CommentNode {
			continue
		}
		if c.Type == xnethtml.TextNode {
			if strings.TrimSpace(c.Data) == "" {
				continue
			}
			return nil, false
		}
		if c.Type != xnethtml.ElementNode {
			return nil, false
		}
		tag := strings.ToLower(c.Data)
		switch tag {
		case "tr":
			if !hasNoSignificantAttrs(c) {
				return nil, false
			}
			rows = append(rows, c)
		case "thead", "tbody", "tfoot":
			if !hasNoSignificantAttrs(c) {
				return nil, false
			}
			sub, ok := collectTableRows(c)
			if !ok {
				return nil, false
			}
			rows = append(rows, sub...)
		default:
			return nil, false
		}
	}
	return rows, true
}

func tableToMD(n *xnethtml.Node, mode inlineMode) (string, bool) {
	if !hasNoSignificantAttrs(n) {
		return "", false
	}
	rows, ok := collectTableRows(n)
	if !ok || len(rows) == 0 {
		return "", false
	}
	type cellData struct {
		text  string
		align string
		isTH  bool
	}
	grid := make([][]cellData, 0, len(rows))
	cols := 0
	for rIdx, tr := range rows {
		var row []cellData
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xnethtml.CommentNode {
				continue
			}
			if c.Type == xnethtml.TextNode {
				if strings.TrimSpace(c.Data) == "" {
					continue
				}
				return "", false
			}
			if c.Type != xnethtml.ElementNode {
				return "", false
			}
			tag := strings.ToLower(c.Data)
			if tag != "th" && tag != "td" {
				return "", false
			}
			align, aok := tableCellAlign(c)
			if !aok {
				return "", false
			}
			txt, tok := inlineChildrenToMD(c, mode, true)
			if !tok || strings.ContainsRune(txt, '\n') {
				return "", false
			}
			row = append(row, cellData{text: txt, align: align, isTH: tag == "th"})
		}
		if len(row) == 0 {
			return "", false
		}
		if rIdx == 0 {
			cols = len(row)
			for _, cell := range row {
				if !cell.isTH {
					return "", false
				}
			}
		} else {
			if len(row) != cols {
				return "", false
			}
			for _, cell := range row {
				if cell.isTH {
					return "", false
				}
			}
		}
		grid = append(grid, row)
	}
	if len(grid) == 0 || cols == 0 {
		return "", false
	}
	colAlign := make([]string, cols)
	for j := range cols {
		colAlign[j] = grid[0][j].align
		for i := 1; i < len(grid); i++ {
			if grid[i][j].align != colAlign[j] {
				return "", false
			}
		}
	}
	var b strings.Builder
	writeRow := func(row []cellData) {
		b.WriteString("|")
		for _, cell := range row {
			b.WriteByte(' ')
			b.WriteString(cell.text)
			b.WriteString(" |")
		}
	}
	writeRow(grid[0])
	b.WriteByte('\n')
	b.WriteString("|")
	for _, a := range colAlign {
		switch a {
		case "left":
			b.WriteString(" :--- |")
		case "center":
			b.WriteString(" :---: |")
		case "right":
			b.WriteString(" ---: |")
		default:
			b.WriteString(" --- |")
		}
	}
	for i := 1; i < len(grid); i++ {
		b.WriteByte('\n')
		writeRow(grid[i])
	}
	return b.String(), true
}

func indentLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = strings.TrimRight(prefix, " ")
		} else {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}

func listItemToMD(li *xnethtml.Node, marker string, mode inlineMode) (string, bool, bool) {
	if !hasNoSignificantAttrs(li) {
		return "", false, false
	}
	var children []*xnethtml.Node
	hasBlock := false
	for c := li.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xnethtml.CommentNode {
			continue
		}
		if c.Type == xnethtml.TextNode && strings.TrimSpace(c.Data) == "" && len(children) == 0 {
			continue
		}
		if c.Type == xnethtml.ElementNode && blockTags[strings.ToLower(c.Data)] {
			hasBlock = true
		}
		children = append(children, c)
	}
	for len(children) > 0 && children[len(children)-1].Type == xnethtml.TextNode && strings.TrimSpace(children[len(children)-1].Data) == "" {
		children = children[:len(children)-1]
	}
	if len(children) == 0 {
		return marker, false, true
	}
	indent := strings.Repeat(" ", len(marker))
	if !hasBlock {
		inner, ok := inlineChildrenToMD(li, mode, false)
		if !ok {
			return "", false, false
		}
		return marker + inner, false, true
	}
	loose := len(children) == 1 && isElementTag(children[0], "p") && hasNoSignificantAttrs(children[0])
	var parts []string
	for _, c := range children {
		if c.Type == xnethtml.TextNode {
			if strings.TrimSpace(c.Data) == "" {
				continue
			}
			return "", false, false
		}
		part, ok := blockNodeToMD(c, mode)
		if !ok {
			return "", false, false
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return marker, false, true
	}
	if len(parts) > 1 {
		loose = true
	}
	var b strings.Builder
	firstLines := strings.Split(parts[0], "\n")
	b.WriteString(marker)
	b.WriteString(firstLines[0])
	for _, line := range firstLines[1:] {
		b.WriteByte('\n')
		if line != "" {
			b.WriteString(indent)
			b.WriteString(line)
		}
	}
	for _, p := range parts[1:] {
		b.WriteString("\n\n")
		b.WriteString(indentLines(p, indent))
	}
	return b.String(), loose, true
}

func listToMD(n *xnethtml.Node, ordered bool, mode inlineMode) (string, bool) {
	for _, a := range n.Attr {
		if ordered && strings.EqualFold(a.Key, "start") && strings.TrimSpace(a.Val) == "1" {
			continue
		}
		return "", false
	}
	var items []string
	anyLoose := false
	idx := 1
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xnethtml.CommentNode {
			continue
		}
		if c.Type == xnethtml.TextNode {
			if strings.TrimSpace(c.Data) == "" {
				continue
			}
			return "", false
		}
		if !isElementTag(c, "li") {
			return "", false
		}
		marker := "- "
		if ordered {
			marker = strconv.Itoa(idx) + ". "
			idx++
		}
		item, loose, ok := listItemToMD(c, marker, mode)
		if !ok {
			return "", false
		}
		if loose {
			anyLoose = true
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return "", false
	}
	sep := "\n"
	if anyLoose {
		sep = "\n\n"
	}
	return strings.Join(items, sep), true
}

func blockquoteToMD(n *xnethtml.Node, mode inlineMode) (string, bool) {
	if !hasNoSignificantAttrs(n) {
		return "", false
	}
	var parts []string
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xnethtml.CommentNode {
			continue
		}
		if c.Type == xnethtml.TextNode {
			if strings.TrimSpace(c.Data) == "" {
				continue
			}
			return "", false
		}
		part, ok := blockNodeToMD(c, mode)
		if !ok {
			return "", false
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "", false
	}
	return indentLines(strings.Join(parts, "\n\n"), "> "), true
}

func blockNodeToMD(n *xnethtml.Node, mode inlineMode) (string, bool) {
	if n.Type != xnethtml.ElementNode {
		return "", false
	}
	tag := strings.ToLower(n.Data)
	switch tag {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		if !hasNoSignificantAttrs(n) {
			return "", false
		}
		level := int(tag[1] - '0')
		inner, ok := inlineChildrenToMD(n, mode, false)
		if !ok || strings.ContainsRune(inner, '\n') {
			return "", false
		}
		return strings.Repeat("#", level) + " " + inner, true
	case "p":
		if !hasNoSignificantAttrs(n) {
			return "", false
		}
		inner, ok := inlineChildrenToMD(n, mode, false)
		if !ok || strings.TrimSpace(inner) == "" {
			return "", false
		}
		return escapeLeadingBlockTrigger(inner), true
	case "hr":
		if !hasNoSignificantAttrs(n) {
			return "", false
		}
		return "---", true
	case "pre":
		lang, body, ok := extractPreCode(n)
		if !ok {
			return "", false
		}
		return formatFencedCode(lang, body), true
	case "blockquote":
		return blockquoteToMD(n, mode)
	case "ul":
		return listToMD(n, false, mode)
	case "ol":
		return listToMD(n, true, mode)
	case "table":
		return tableToMD(n, mode)
	default:
		return "", false
	}
}

func writeEncodedRawByte(b *strings.Builder, ch byte, escapeMath bool) {
	switch ch {
	case '&':
		b.WriteString("&amp;")
	case '<':
		b.WriteString("&lt;")
	case '>':
		b.WriteString("&gt;")
	case '[':
		b.WriteString("&#91;")
	case '`':
		b.WriteString("&#96;")
	case '$':
		if escapeMath {
			b.WriteString("&#36;")
		} else {
			b.WriteByte('$')
		}
	case '\\':
		if escapeMath {
			b.WriteString("&#92;")
		} else {
			b.WriteByte('\\')
		}
	default:
		b.WriteByte(ch)
	}
}

func encodeSafeRawText(s string, inPre bool, rawTextTag bool, escapeMath bool) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	if rawTextTag {
		return norm
	}
	if inPre {
		var b strings.Builder
		b.Grow(len(norm))
		lines := strings.Split(norm, "\n")
		skipNextNL := false
		for idx, line := range lines {
			if idx > 0 && !skipNextNL {
				b.WriteByte('\n')
			}
			skipNextNL = false
			if idx < len(lines)-1 && strings.Trim(line, " \t") == "" {
				b.WriteString(line)
				b.WriteString("&#10;")
				skipNextNL = true
				continue
			}
			for i := range len(line) {
				writeEncodedRawByte(&b, line[i], escapeMath)
			}
		}
		return b.String()
	}
	var b strings.Builder
	b.Grow(len(norm))
	lines := strings.Split(norm, "\n")
	var nonBlank []string
	for _, line := range lines {
		if strings.Trim(line, " \t") == "" {
			continue
		}
		nonBlank = append(nonBlank, line)
	}
	joined := strings.Join(nonBlank, "\n")
	if len(nonBlank) == 0 && norm != "" {
		joined = " "
	}
	for i := range len(joined) {
		writeEncodedRawByte(&b, joined[i], escapeMath)
	}
	return b.String()
}

func writeSafeRawNode(b *strings.Builder, n *xnethtml.Node, preDepth int, rawTextTag bool, escapeMath bool) {
	switch n.Type {
	case xnethtml.CommentNode:
		return
	case xnethtml.TextNode:
		b.WriteString(encodeSafeRawText(n.Data, preDepth > 0, rawTextTag, escapeMath))
	case xnethtml.ElementNode:
		tag := strings.ToLower(n.Data)
		if tag == "i" {
			tag = "em"
		}
		b.WriteByte('<')
		b.WriteString(tag)
		for _, a := range n.Attr {
			k := strings.ToLower(a.Key)
			b.WriteByte(' ')
			b.WriteString(k)
			if booleanAttrs[k] && (a.Val == "" || strings.EqualFold(a.Val, k)) {
				continue
			}
			b.WriteString(`="`)
			b.WriteString(html.EscapeString(a.Val))
			b.WriteByte('"')
		}
		b.WriteByte('>')
		if voidTags[tag] {
			return
		}
		if (tag == "pre" || tag == "textarea") && n.FirstChild != nil && n.FirstChild.Type == xnethtml.TextNode {
			if strings.HasPrefix(n.FirstChild.Data, "\n") || strings.HasPrefix(n.FirstChild.Data, "\r") {
				b.WriteString("&#10;")
			}
		}
		nextPre := preDepth
		if tag == "pre" || tag == "textarea" || hasWhiteSpacePre(n.Attr) {
			nextPre++
		}
		nextRaw := rawTextTag || tag == "script" || tag == "style"
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeSafeRawNode(b, c, nextPre, nextRaw, escapeMath)
		}
		b.WriteString("</")
		b.WriteString(tag)
		b.WriteByte('>')
	}
}

func renderSafeRawHTMLNodesOpts(nodes []*xnethtml.Node, escapeMath bool) string {
	var b strings.Builder
	isBlock := len(nodes) == 1 && nodes[0].Type == xnethtml.ElementNode && blockTags[strings.ToLower(nodes[0].Data)]
	if !isBlock {
		b.WriteString("<p>")
	}
	for _, n := range nodes {
		writeSafeRawNode(&b, n, 0, false, escapeMath)
	}
	if !isBlock {
		b.WriteString("</p>")
	}
	return strings.TrimSpace(b.String())
}

func renderSafeRawHTMLNodes(nodes []*xnethtml.Node) string {
	return renderSafeRawHTMLNodesOpts(nodes, false)
}

func renderSafeRawHTMLNodesEscapeMath(nodes []*xnethtml.Node) string {
	return renderSafeRawHTMLNodesOpts(nodes, true)
}

func verifyBlockMD(cand, blockHTML, baseURL string) bool {
	rendered, err := MarkdownToHTML(cand)
	if err != nil {
		return false
	}
	return EquivHTML(rendered, blockHTML, baseURL)
}

func convertTopBlock(blk topBlock, baseURL string) (string, bool) {
	var target *xnethtml.Node
	if len(blk.nodes) == 1 && blk.nodes[0].Type == xnethtml.ElementNode && blockTags[strings.ToLower(blk.nodes[0].Data)] {
		target = blk.nodes[0]
	} else if len(blk.nodes) > 0 {
		wrapper := &xnethtml.Node{Type: xnethtml.ElementNode, DataAtom: atom.P, Data: "p"}
		for _, child := range blk.nodes {
			wrapper.AppendChild(cloneSubtree(child))
		}
		target = wrapper
	}
	if target != nil {
		for _, mode := range []inlineMode{inlinePureMD, inlineHybridMD, inlineAllHTML} {
			if cand, ok := blockNodeToMD(target, mode); ok && verifyBlockMD(cand, blk.html, baseURL) {
				return cand, true
			}
		}
	}
	raw := renderSafeRawHTMLNodes(blk.nodes)
	if verifyBlockMD(raw, blk.html, baseURL) {
		return raw, true
	}
	rawEsc := renderSafeRawHTMLNodesEscapeMath(blk.nodes)
	if verifyBlockMD(rawEsc, blk.html, baseURL) {
		return rawEsc, true
	}
	return raw, false
}

func cloneSubtree(n *xnethtml.Node) *xnethtml.Node {
	cp := &xnethtml.Node{
		Type:      n.Type,
		DataAtom:  n.DataAtom,
		Data:      n.Data,
		Namespace: n.Namespace,
		Attr:      append([]xnethtml.Attribute(nil), n.Attr...),
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		cp.AppendChild(cloneSubtree(c))
	}
	return cp
}

func HTMLToMarkdown(htmlSrc, baseURL string) (string, error) {
	if strings.TrimSpace(htmlSrc) == "" {
		return "", nil
	}
	blocks, err := splitTopBlocks(htmlSrc, baseURL)
	if err != nil {
		return "", err
	}
	if len(blocks) == 0 {
		return "", nil
	}
	mdBlocks := make([]string, len(blocks))
	for i, blk := range blocks {
		cand, _ := convertTopBlock(blk, baseURL)
		mdBlocks[i] = cand
	}
	assemble := func(parts []string) string {
		return strings.Join(parts, "\n\n") + "\n"
	}
	full := assemble(mdBlocks)
	rendered, err := MarkdownToHTML(full)
	if err == nil && EquivHTML(rendered, htmlSrc, baseURL) {
		return full, nil
	}

	adjusted := make([]string, len(mdBlocks))
	copy(adjusted, mdBlocks)
	for i := 1; i < len(blocks); i++ {
		if len(blocks[i].nodes) == 1 && len(blocks[i-1].nodes) == 1 &&
			blocks[i].nodes[0].Type == xnethtml.ElementNode && blocks[i-1].nodes[0].Type == xnethtml.ElementNode {
			tCur := strings.ToLower(blocks[i].nodes[0].Data)
			tPrev := strings.ToLower(blocks[i-1].nodes[0].Data)
			if (tCur == "ul" && tPrev == "ul") || (tCur == "ol" && tPrev == "ol") || (tCur == "blockquote" && tPrev == "blockquote") {
				adjusted[i] = renderSafeRawHTMLNodes(blocks[i].nodes)
			}
		}
	}
	full = assemble(adjusted)
	if rendered, err = MarkdownToHTML(full); err == nil && EquivHTML(rendered, htmlSrc, baseURL) {
		return full, nil
	}

	for i := range blocks {
		adjusted[i] = renderSafeRawHTMLNodes(blocks[i].nodes)
	}
	full = assemble(adjusted)
	if rendered, err = MarkdownToHTML(full); err == nil && EquivHTML(rendered, htmlSrc, baseURL) {
		return full, nil
	}

	for i := range blocks {
		adjusted[i] = renderSafeRawHTMLNodesEscapeMath(blocks[i].nodes)
	}
	full = assemble(adjusted)
	if rendered, err = MarkdownToHTML(full); err == nil && EquivHTML(rendered, htmlSrc, baseURL) {
		return full, nil
	}
	return "", errors.New("cannot losslessly convert HTML to Markdown")
}
