package transclude

import "strings"

type MathSpan struct {
	Start   int
	End     int
	Display bool
}

func isBackslashEscaped(s string, pos int) bool {
	count := 0
	for i := pos - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

type blankLineScanner struct {
	s         string
	pos       int
	lineBlank bool
}

func (b *blankLineScanner) reaches(end int) bool {
	for ; b.pos < end; b.pos++ {
		switch b.s[b.pos] {
		case '\n':
			if b.lineBlank {
				return true
			}
			b.lineBlank = true
		case ' ', '\t', '\r':
		default:
			b.lineBlank = false
		}
	}
	return false
}

type nextIndex struct {
	s        string
	find     func(string, int) int
	from, at int
}

func newNextIndex(s string, find func(string) int) *nextIndex {
	return &nextIndex{s: s, find: func(t string, pos int) int {
		i := find(t[pos:])
		if i < 0 {
			return -1
		}
		return pos + i
	}, from: len(s) + 1}
}

func newUnescapedIndex(s, seq string) *nextIndex {
	return &nextIndex{s: s, find: func(t string, pos int) int {
		for pos < len(t) {
			i := strings.Index(t[pos:], seq)
			if i < 0 {
				return -1
			}
			at := pos + i
			if !isBackslashEscaped(t, at) {
				return at
			}
			pos = at + 1
		}
		return -1
	}, from: len(s) + 1}
}

func (n *nextIndex) after(pos int) int {
	if pos < n.from || (n.at >= 0 && pos > n.at) {
		n.from = pos
		n.at = n.find(n.s, pos)
	}
	return n.at
}

type nextBlankLine struct {
	s               string
	from, open, end int
}

func (n *nextBlankLine) after(pos int) int {
	if pos < n.from || (n.end >= 0 && pos > n.open) {
		n.from = pos
		scan := blankLineScanner{s: n.s, pos: pos}
		n.end, n.open = -1, -1
		if scan.reaches(len(n.s)) {
			n.end = scan.pos
			n.open = strings.LastIndexByte(n.s[:scan.pos], '\n')
		}
	}
	return n.end
}

type mathScanner struct {
	s      string
	closes map[string]*nextIndex
	blank  nextBlankLine
}

func newMathScanner(s string) *mathScanner {
	m := &mathScanner{s: s, closes: map[string]*nextIndex{}, blank: nextBlankLine{s: s, from: len(s) + 1}}
	for _, seq := range []string{"$", "$$", `\)`, `\]`} {
		m.closes[seq] = newUnescapedIndex(s, seq)
	}
	return m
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

func (m *mathScanner) findMathEnd(start int, closeSeq string, allowBlankLine bool) int {
	s := m.s
	next := m.closes[closeSeq].after(start)
	if next < 0 {
		return -1
	}
	if !allowBlankLine {
		if blank := m.blank.after(start); blank >= 0 && blank < next {
			return -1
		}
	}
	blank := blankLineScanner{s: s, pos: start}
	braces := 0
	i := start
	for i < len(s) {
		if !allowBlankLine && s[i] == '\n' && blank.reaches(i+1) {
			return -1
		}
		if braces == 0 && strings.HasPrefix(s[i:], closeSeq) {
			if closeSeq == "$" && i == start {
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

func maskReferenceDestinations(text, baseMask string) string {
	refs := extractWithMask(text, baseMask)
	if len(refs) == 0 {
		return baseMask
	}
	buf := []byte(baseMask)
	for _, r := range refs {
		blankSpan(buf, r.Start, r.End)
	}
	return string(buf)
}

func ScanPlainMath(text string) []MathSpan {
	spans, _ := scanMathString(text)
	return spans
}

func ScanMath(text string) ([]MathSpan, []int) {
	return scanMathWithMask(text, masked(text))
}

func scanMathWithMask(text, baseMask string) ([]MathSpan, []int) {
	return scanMathString(maskReferenceDestinations(text, baseMask))
}

func scanMathString(m string) ([]MathSpan, []int) {
	if !strings.ContainsAny(m, `$(\`) {
		return nil, nil
	}
	ms := newMathScanner(m)
	var spans []MathSpan
	var escapedDollars []int
	pos := 0
	for pos < len(m) {
		if m[pos] == '\\' && pos+1 < len(m) && !isBackslashEscaped(m, pos) {
			next := m[pos+1]
			if next == '$' {
				escapedDollars = append(escapedDollars, pos)
				pos += 2
				continue
			}
			if next == '[' {
				if closeIdx := ms.findMathEnd(pos+2, `\]`, true); closeIdx >= 0 {
					spans = append(spans, MathSpan{Start: pos, End: closeIdx + 2, Display: true})
					pos = closeIdx + 2
					continue
				}
				pos += 2
				continue
			}
			if next == '(' {
				if closeIdx := ms.findMathEnd(pos+2, `\)`, false); closeIdx >= 0 {
					spans = append(spans, MathSpan{Start: pos, End: closeIdx + 2, Display: false})
					pos = closeIdx + 2
					continue
				}
				pos += 2
				continue
			}
		}
		if m[pos] == '$' && !isBackslashEscaped(m, pos) {
			if pos+1 < len(m) && m[pos+1] == '$' {
				if closeIdx := ms.findMathEnd(pos+2, "$$", true); closeIdx >= 0 {
					spans = append(spans, MathSpan{Start: pos, End: closeIdx + 2, Display: true})
					pos = closeIdx + 2
					continue
				}
				pos += 2
				continue
			}
			if closeIdx := ms.findMathEnd(pos+1, "$", false); closeIdx >= 0 {
				spans = append(spans, MathSpan{Start: pos, End: closeIdx + 1, Display: false})
				pos = closeIdx + 1
				continue
			}
		}
		pos++
	}
	return spans, escapedDollars
}

func maskedWithMath(text string) string {
	m := masked(text)
	spans, _ := scanMathWithMask(text, m)
	if len(spans) == 0 {
		return m
	}
	buf := []byte(m)
	for _, sp := range spans {
		blankSpan(buf, sp.Start, sp.End)
	}
	return string(buf)
}

func trimSpaceBytes(s string) string {
	return strings.TrimSpace(s)
}
