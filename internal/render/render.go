package render

import (
	"bytes"
	"fmt"
	"html"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
	xnethtml "golang.org/x/net/html"

	"github.com/youthesame/elport/internal/transclude"
)

var codeLanguageAliases = map[string]string{
	"sh":     "bash",
	"zsh":    "bash",
	"shell":  "bash",
	"yml":    "yaml",
	"py":     "python",
	"js":     "javascript",
	"ts":     "javascript",
	"rb":     "ruby",
	"rs":     "rust",
	"tex":    "latex",
	"c++":    "cpp",
	"cxx":    "cpp",
	"golang": "go",
}

func mapCodeLanguage(raw []byte) []byte {
	s := string(raw)
	if mapped, ok := codeLanguageAliases[strings.ToLower(s)]; ok {
		return []byte(mapped)
	}
	return raw
}

type elabHTMLRenderer struct{}

func (r *elabHTMLRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(extast.KindStrikethrough, r.renderStrikethrough)
	reg.Register(ast.KindFencedCodeBlock, r.renderFencedCodeBlock)
}

func (r *elabHTMLRenderer) renderStrikethrough(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.WriteString("<s>")
	} else {
		_, _ = w.WriteString("</s>")
	}
	return ast.WalkContinue, nil
}

func (r *elabHTMLRenderer) renderFencedCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.FencedCodeBlock)
	if entering {
		_, _ = w.WriteString("<pre")
		if language := n.Language(source); len(language) > 0 {
			_, _ = w.WriteString(` class="language-`)
			gmhtml.DefaultWriter.Write(w, mapCodeLanguage(language))
			_ = w.WriteByte('"')
		}
		_, _ = w.WriteString("><code>")
		for i := range n.Lines().Len() {
			line := n.Lines().At(i)
			gmhtml.DefaultWriter.RawWrite(w, line.Value(source))
		}
	} else {
		_, _ = w.WriteString("</code></pre>\n")
	}
	return ast.WalkContinue, nil
}

var markdownEngine = goldmark.New(
	goldmark.WithExtensions(
		extension.NewTable(
			extension.WithTableCellAlignMethod(extension.TableCellAlignStyle),
		),
		extension.Strikethrough,
		extension.Linkify,
	),
	goldmark.WithRendererOptions(
		gmhtml.WithUnsafe(),
		renderer.WithNodeRenderers(
			util.Prioritized(&elabHTMLRenderer{}, 100),
		),
	),
)

type replacementItem struct {
	start int
	end   int
	value string
}

func uniquePlaceholderPrefix(src string) string {
	prefix := "ELPORTTEX"
	for strings.Contains(src, prefix) {
		prefix += "X"
	}
	return prefix
}

func matchHTMLCharRef(s string) int {
	if len(s) < 3 || s[0] != '&' {
		return 0
	}
	i := 1
	if s[i] == '#' {
		i++
		if i >= len(s) {
			return 0
		}
		if s[i] == 'x' || s[i] == 'X' {
			i++
			dStart := i
			for i < len(s) && i-dStart < 8 && ((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f') || (s[i] >= 'A' && s[i] <= 'F')) {
				i++
			}
			if i == dStart || i >= len(s) || s[i] != ';' {
				return 0
			}
			cand := s[:i+1]
			if html.UnescapeString(cand) != cand {
				return i + 1
			}
			return 0
		}
		dStart := i
		for i < len(s) && i-dStart < 8 && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == dStart || i >= len(s) || s[i] != ';' {
			return 0
		}
		cand := s[:i+1]
		if html.UnescapeString(cand) != cand {
			return i + 1
		}
		return 0
	}
	nStart := i
	for i < len(s) && i-nStart < 32 && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	if i == nStart || i >= len(s) || s[i] != ';' {
		return 0
	}
	cand := s[:i+1]
	if html.UnescapeString(cand) != cand {
		return i + 1
	}
	return 0
}

func escapeMathHTML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		switch s[i] {
		case '<':
			b.WriteString("&lt;")
			i++
		case '>':
			b.WriteString("&gt;")
			i++
		case '"':
			b.WriteString("&#34;")
			i++
		case '\'':
			b.WriteString("&#39;")
			i++
		case '&':
			if n := matchHTMLCharRef(s[i:]); n > 0 {
				b.WriteString(s[i : i+n])
				i += n
			} else {
				b.WriteString("&amp;")
				i++
			}
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

func protectMath(md string) (string, map[string]string) {
	spans, escapedDollars := transclude.ScanMath(md)
	if len(spans) == 0 && len(escapedDollars) == 0 {
		return md, nil
	}
	items := make([]replacementItem, 0, len(spans)+len(escapedDollars))
	for _, sp := range spans {
		items = append(items, replacementItem{
			start: sp.Start,
			end:   sp.End,
			value: escapeMathHTML(md[sp.Start:sp.End]),
		})
	}
	for _, pos := range escapedDollars {
		items = append(items, replacementItem{
			start: pos,
			end:   pos + 2,
			value: `\$`,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].start < items[j].start
	})

	prefix := uniquePlaceholderPrefix(md)
	tokens := make(map[string]string, len(items))
	var b strings.Builder
	pos := 0
	for i, it := range items {
		if it.start < pos {
			continue
		}
		tok := fmt.Sprintf("%s%dEND", prefix, i)
		tokens[tok] = it.value
		b.WriteString(md[pos:it.start])
		b.WriteString(tok)
		pos = it.end
	}
	b.WriteString(md[pos:])
	return b.String(), tokens
}

func rewriteItalicTags(src string) string {
	if !strings.ContainsAny(src, "iI") || !strings.ContainsRune(src, '<') {
		return src
	}
	z := xnethtml.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	b.Grow(len(src))
	rawDepth := 0
	for {
		tt := z.Next()
		if tt == xnethtml.ErrorToken {
			break
		}
		raw := string(z.Raw())
		switch tt {
		case xnethtml.StartTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if preformattedTags[tag] {
				rawDepth++
				b.WriteString(raw)
			} else if tag == "i" && rawDepth == 0 {
				b.WriteString("<em")
				b.WriteString(raw[2:])
			} else {
				b.WriteString(raw)
			}
		case xnethtml.SelfClosingTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "i" && rawDepth == 0 {
				b.WriteString("<em")
				b.WriteString(raw[2:])
			} else {
				b.WriteString(raw)
			}
		case xnethtml.EndTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if preformattedTags[tag] && rawDepth > 0 {
				rawDepth--
				b.WriteString(raw)
			} else if tag == "i" && rawDepth == 0 {
				b.WriteString("</em>")
			} else {
				b.WriteString(raw)
			}
		default:
			b.WriteString(raw)
		}
	}
	return b.String()
}

func MarkdownToHTML(md string) (string, error) {
	protected, tokens := protectMath(md)
	var buf bytes.Buffer
	if err := markdownEngine.Convert([]byte(protected), &buf); err != nil {
		return "", err
	}
	out := rewriteItalicTags(buf.String())
	if len(tokens) > 0 {
		pairs := make([]string, 0, len(tokens)*2)
		for tok, val := range tokens {
			pairs = append(pairs, tok, val)
		}
		out = strings.NewReplacer(pairs...).Replace(out)
	}
	return out, nil
}
