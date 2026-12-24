package render

import (
	"strings"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	xnethtml "golang.org/x/net/html"
)

const maxLCSCells = 4_000_000

type PreserveResult struct {
	Body          string
	OutgoingBody  string
	LossyConflict bool
}

type sourceInterval struct {
	start int
	end   int
}

type localInterval struct {
	raw          string
	curOutRaw    string
	renderedHTML string
	canPreserve  bool
	blockStart   int
	blockCount   int
	wholeHTML    string
	wholeCanons  []string
}

func nodeByteBounds(n ast.Node) (int, int, bool) {
	found := false
	minStart := 0
	maxEnd := 0
	include := func(start, stop int) {
		if !found || start < minStart {
			minStart = start
		}
		if !found || stop > maxEnd {
			maxEnd = stop
		}
		found = true
	}
	_ = ast.Walk(n, func(cur ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if cur.Type() != ast.TypeBlock {
			return ast.WalkSkipChildren, nil
		}
		lines := cur.Lines()
		if lines != nil {
			for i := range lines.Len() {
				seg := lines.At(i)
				include(seg.Start, seg.Stop)
			}
		}
		if hb, ok := cur.(*ast.HTMLBlock); ok && hb.HasClosure() {
			include(hb.ClosureLine.Start, hb.ClosureLine.Stop)
		}
		return ast.WalkContinue, nil
	})
	return minStart, maxEnd, found
}

func lineStartOf(src string, pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos > len(src) {
		pos = len(src)
	}
	idx := strings.LastIndexByte(src[:pos], '\n')
	if idx < 0 {
		return 0
	}
	return idx + 1
}

func lineEndOf(src string, pos int) int {
	if pos >= len(src) {
		return len(src)
	}
	idx := strings.IndexByte(src[pos:], '\n')
	if idx < 0 {
		return len(src)
	}
	return pos + idx + 1
}

func prevLineStart(src string, lineStart int) int {
	if lineStart <= 0 {
		return 0
	}
	return lineStartOf(src, lineStart-1)
}

func stripContainerMarkers(line string) string {
	s := strings.TrimLeft(line, " \t")
	for {
		switch {
		case strings.HasPrefix(s, ">"):
			s = strings.TrimLeft(s[1:], " \t")
		case strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") || strings.HasPrefix(s, "+ "):
			s = strings.TrimLeft(s[2:], " \t")
		default:
			i := 0
			for i < len(s) && i < 9 && s[i] >= '0' && s[i] <= '9' {
				i++
			}
			if i > 0 && i < len(s) && (s[i] == '.' || s[i] == ')') && i+1 < len(s) && (s[i+1] == ' ' || s[i+1] == '\t') {
				s = strings.TrimLeft(s[i+2:], " \t")
				continue
			}
			return s
		}
	}
}

func isFenceLine(line string) bool {
	s := stripContainerMarkers(line)
	return strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~")
}

func isSetextUnderline(line string) bool {
	s := strings.TrimSpace(line)
	if s == "" {
		return false
	}
	ch := s[0]
	if ch != '=' && ch != '-' {
		return false
	}
	for i := range len(s) {
		if s[i] != ch {
			return false
		}
	}
	return true
}

func isTableDelimiterRow(line string) bool {
	s := strings.TrimSpace(line)
	if !strings.ContainsRune(s, '-') {
		return false
	}
	for i := range len(s) {
		switch s[i] {
		case '|', '-', ':', ' ', '\t':
		default:
			return false
		}
	}
	return true
}

func startsWithFencedCode(n ast.Node) bool {
	for cur := n; cur != nil; cur = cur.FirstChild() {
		if cur.Kind() == ast.KindFencedCodeBlock {
			return true
		}
		if cur.Kind() != ast.KindBlockquote && cur.Kind() != ast.KindList && cur.Kind() != ast.KindListItem {
			return false
		}
	}
	return false
}

func endsWithFencedCode(n ast.Node) bool {
	for cur := n; cur != nil; cur = cur.LastChild() {
		if cur.Kind() == ast.KindFencedCodeBlock {
			return true
		}
		if cur.Kind() != ast.KindBlockquote && cur.Kind() != ast.KindList && cur.Kind() != ast.KindListItem {
			return false
		}
	}
	return false
}

func splitLocalSourceChunks(src string) []sourceInterval {
	if strings.TrimSpace(src) == "" {
		return nil
	}
	doc := markdownEngine.Parser().Parse(text.NewReader([]byte(src)))

	var starts []int
	cursor := 0
	for child := doc.FirstChild(); child != nil; child = child.NextSibling() {
		lo, hi, ok := nodeByteBounds(child)
		if !ok {
			pos := cursor
			for pos < len(src) {
				le := lineEndOf(src, pos)
				if strings.TrimSpace(src[pos:le]) != "" {
					lo = pos
					hi = le
					ok = true
					break
				}
				pos = le
			}
			if ok && child.Kind() == ast.KindFencedCodeBlock && isFenceLine(src[lo:hi]) {
				nextEnd := lineEndOf(src, hi)
				if hi < len(src) && isFenceLine(src[hi:nextEnd]) {
					hi = nextEnd
				}
			}
		}
		if !ok {
			continue
		}
		start := lineStartOf(src, lo)
		end := hi
		if end > start && end <= len(src) && src[end-1] != '\n' {
			end = lineEndOf(src, end)
		}
		if startsWithFencedCode(child) && start > cursor {
			prev := prevLineStart(src, start)
			if prev >= cursor && isFenceLine(src[prev:start]) {
				start = prev
			}
		}
		if endsWithFencedCode(child) && end < len(src) {
			nextEnd := lineEndOf(src, end)
			if isFenceLine(src[end:nextEnd]) {
				end = nextEnd
			}
		}
		if child.Kind() == ast.KindHeading && end < len(src) {
			nextEnd := lineEndOf(src, end)
			if isSetextUnderline(src[end:nextEnd]) {
				end = nextEnd
			}
		}
		if child.Kind() == extast.KindTable && end < len(src) {
			nextEnd := lineEndOf(src, end)
			if isTableDelimiterRow(src[end:nextEnd]) {
				end = nextEnd
			}
		}
		if start < cursor {
			start = cursor
		}
		if end < start {
			end = start
		}
		if len(starts) == 0 || start > starts[len(starts)-1] {
			starts = append(starts, start)
		}
		cursor = end
	}

	if len(starts) == 0 {
		return []sourceInterval{{start: 0, end: len(src)}}
	}
	starts[0] = 0
	out := make([]sourceInterval, len(starts))
	for i := range starts {
		end := len(src)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		out[i] = sourceInterval{start: starts[i], end: end}
	}
	return out
}

func applyOutgoing(s string, toOutgoing func(string) string) string {
	if toOutgoing == nil {
		return s
	}
	return toOutgoing(s)
}

func alignLocalIntervals(localBase, outgoingBase, currentOutgoing, baseURL string) ([]localInterval, bool, error) {
	localChunks := splitLocalSourceChunks(localBase)
	if len(localChunks) == 0 {
		return nil, true, nil
	}
	baseChunks := splitLocalSourceChunks(outgoingBase)
	curChunks := splitLocalSourceChunks(currentOutgoing)
	if len(baseChunks) != len(localChunks) || len(curChunks) != len(localChunks) {
		return nil, false, nil
	}
	buildInterval := func(cStart, cEnd, blockCursor int) (localInterval, bool, error) {
		baseSlice := outgoingBase[baseChunks[cStart].start:baseChunks[cEnd].end]
		rendered, err := MarkdownToHTML(baseSlice)
		if err != nil {
			return localInterval{}, false, err
		}
		blks, err := splitTopBlocks(rendered, baseURL)
		if err != nil {
			return localInterval{}, false, err
		}
		if len(blks) == 0 {
			return localInterval{}, false, nil
		}
		raw := strings.Trim(localBase[localChunks[cStart].start:localChunks[cEnd].end], "\n")
		baseOutRaw := strings.Trim(baseSlice, "\n")
		curOutRaw := strings.Trim(currentOutgoing[curChunks[cStart].start:curChunks[cEnd].end], "\n")
		canPreserve := curOutRaw == baseOutRaw
		if !canPreserve {
			if curHTML, cerr := MarkdownToHTML(curOutRaw); cerr == nil {
				canPreserve = EquivHTML(curHTML, rendered, baseURL)
			}
		}
		return localInterval{
			raw:          raw,
			curOutRaw:    curOutRaw,
			renderedHTML: rendered,
			canPreserve:  canPreserve,
			blockStart:   blockCursor,
			blockCount:   len(blks),
		}, true, nil
	}

	var intervals []localInterval
	var intervalStarts []int
	pendingIdx := -1
	blockCursor := 0
	for idx := range localChunks {
		cStart := idx
		if pendingIdx >= 0 {
			cStart = pendingIdx
		}
		iv, hasBlocks, err := buildInterval(cStart, idx, blockCursor)
		if err != nil {
			return nil, false, err
		}
		if !hasBlocks {
			if pendingIdx < 0 {
				pendingIdx = idx
			}
			continue
		}
		pendingIdx = -1
		intervals = append(intervals, iv)
		intervalStarts = append(intervalStarts, cStart)
		blockCursor += iv.blockCount
	}
	if pendingIdx >= 0 {
		if len(intervals) == 0 {
			return nil, false, nil
		}
		lastIdx := len(intervals) - 1
		blockCursor -= intervals[lastIdx].blockCount
		iv, hasBlocks, err := buildInterval(intervalStarts[lastIdx], len(localChunks)-1, blockCursor)
		if err != nil || !hasBlocks {
			return nil, false, err
		}
		intervals[lastIdx] = iv
		blockCursor += iv.blockCount
	}

	fullLocalHTML, err := MarkdownToHTML(outgoingBase)
	if err != nil {
		return nil, false, err
	}
	fullLocalBlocks, err := splitTopBlocks(fullLocalHTML, baseURL)
	if err != nil {
		return nil, false, err
	}
	if len(fullLocalBlocks) != blockCursor {
		return nil, false, nil
	}
	for i := range intervals {
		bs := intervals[i].blockStart
		bc := intervals[i].blockCount
		canons := make([]string, bc)
		var hb strings.Builder
		for k := range bc {
			if k > 0 {
				hb.WriteByte('\n')
			}
			hb.WriteString(fullLocalBlocks[bs+k].html)
			canons[k] = fullLocalBlocks[bs+k].canon
		}
		intervals[i].wholeHTML = hb.String()
		intervals[i].wholeCanons = canons
	}
	return intervals, true, nil
}

func lcsPairs(a, b []string) [][2]int {
	m, n := len(a), len(b)
	if m == 0 || n == 0 {
		return nil
	}
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var pairs [][2]int
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			pairs = append(pairs, [2]int{i, j})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			i++
		} else {
			j++
		}
	}
	return pairs
}

func fullDocHasLocalLoss(outgoingBase, remoteBaseHTML, baseURL string) bool {
	if strings.TrimSpace(outgoingBase) == "" {
		return false
	}
	renderedFull, err := MarkdownToHTML(outgoingBase)
	if err != nil {
		return true
	}
	return HasLocalLoss(renderedFull, remoteBaseHTML, baseURL)
}

func singleElementTag(blk topBlock) string {
	if len(blk.nodes) == 1 && blk.nodes[0].Type == xnethtml.ElementNode {
		return strings.ToLower(blk.nodes[0].Data)
	}
	return ""
}

func isFusibleBlockTag(tag string) bool {
	return tag == "ul" || tag == "ol" || tag == "blockquote"
}

func HTMLToMarkdownPreserving(
	localBase string,
	remoteBaseHTML string,
	remoteHTML string,
	baseURL string,
	toOutgoing func(string) string,
	localizeBlock func(string) (string, error),
) (PreserveResult, error) {
	out := applyOutgoing(localBase, toOutgoing)
	return HTMLToMarkdownPreservingBases(localBase, out, out, remoteBaseHTML, remoteHTML, baseURL, localizeBlock, "", "", false)
}

func HTMLToMarkdownPreservingBases(
	localBase string,
	outgoingBase string,
	currentOutgoing string,
	remoteBaseHTML string,
	remoteHTML string,
	baseURL string,
	localizeBlock func(string) (string, error),
	precomputedFull string,
	precomputedFullOutgoing string,
	hasPrecomputed bool,
) (PreserveResult, error) {
	if outgoingBase == "" && localBase != "" {
		outgoingBase = currentOutgoing
	}
	if EquivHTML(remoteBaseHTML, remoteHTML, baseURL) {
		if outgoingBase == currentOutgoing {
			return PreserveResult{Body: localBase, OutgoingBody: outgoingBase}, nil
		}
		baseFullHTML, berr := MarkdownToHTML(outgoingBase)
		curFullHTML, cerr := MarkdownToHTML(currentOutgoing)
		if berr == nil && cerr == nil && EquivHTML(curFullHTML, baseFullHTML, baseURL) {
			return PreserveResult{Body: localBase, OutgoingBody: currentOutgoing}, nil
		}
	}

	fullLocalized := precomputedFull
	fullOutgoing := precomputedFullOutgoing
	if !hasPrecomputed && strings.TrimSpace(remoteHTML) != "" {
		fullRemoteMD, err := HTMLToMarkdown(remoteHTML, baseURL)
		if err != nil {
			return PreserveResult{}, err
		}
		fullOutgoing = fullRemoteMD
		fullLocalized = fullRemoteMD
		if localizeBlock != nil && fullRemoteMD != "" {
			fullLocalized, err = localizeBlock(fullRemoteMD)
			if err != nil {
				return PreserveResult{}, err
			}
		}
	}

	baseBlocks, err := splitTopBlocks(remoteBaseHTML, baseURL)
	if err != nil {
		return PreserveResult{}, err
	}
	newBlocks, err := splitTopBlocks(remoteHTML, baseURL)
	if err != nil {
		return PreserveResult{}, err
	}
	intervals, aligned, err := alignLocalIntervals(localBase, outgoingBase, currentOutgoing, baseURL)
	if err != nil {
		return PreserveResult{}, err
	}
	totalIntervalBlocks := 0
	if len(intervals) > 0 {
		last := intervals[len(intervals)-1]
		totalIntervalBlocks = last.blockStart + last.blockCount
	}

	if !aligned || totalIntervalBlocks != len(baseBlocks) || (len(baseBlocks) > 0 && len(newBlocks) > maxLCSCells/len(baseBlocks)) {
		ambiguousRewrite := strings.TrimSpace(localBase) != "" && strings.TrimSpace(localBase) != strings.TrimSpace(fullLocalized)
		return PreserveResult{
			Body:          fullLocalized,
			OutgoingBody:  fullOutgoing,
			LossyConflict: ambiguousRewrite || fullDocHasLocalLoss(outgoingBase, remoteBaseHTML, baseURL),
		}, nil
	}

	owner := make([]int, len(baseBlocks))
	for i, iv := range intervals {
		for k := range iv.blockCount {
			owner[iv.blockStart+k] = i
		}
	}

	baseCanons := make([]string, len(baseBlocks))
	for i, blk := range baseBlocks {
		baseCanons[i] = blk.canon
	}
	newCanons := make([]string, len(newBlocks))
	for i, blk := range newBlocks {
		newCanons[i] = blk.canon
	}

	pairs := lcsPairs(baseCanons, newCanons)
	matchedNewToBase := make(map[int]int, len(pairs))
	for _, p := range pairs {
		matchedNewToBase[p[1]] = p[0]
	}

	localizePart := func(part string) (string, error) {
		if localizeBlock != nil && part != "" {
			localized, lerr := localizeBlock(part)
			if lerr != nil {
				return "", lerr
			}
			part = localized
		}
		return strings.TrimRight(part, "\n"), nil
	}

	keptInterval := make([]bool, len(intervals))
	outParts := make([]string, 0, len(newBlocks))
	verifyParts := make([]string, 0, len(newBlocks))
	partNewIndices := make([]int, 0, len(newBlocks))
	expectedCanons := make([]string, 0, len(newBlocks))
	for j := 0; j < len(newBlocks); {
		if b0, ok := matchedNewToBase[j]; ok {
			ivIdx := owner[b0]
			iv := intervals[ivIdx]
			if iv.canPreserve && b0 == iv.blockStart && j+iv.blockCount <= len(newBlocks) {
				fullSpanMatch := true
				for k := 1; k < iv.blockCount; k++ {
					bk, okk := matchedNewToBase[j+k]
					if !okk || bk != b0+k {
						fullSpanMatch = false
						break
					}
				}
				if fullSpanMatch {
					keptInterval[ivIdx] = true
					outParts = append(outParts, iv.raw)
					verifyParts = append(verifyParts, iv.curOutRaw)
					partNewIndices = append(partNewIndices, -1)
					expectedCanons = append(expectedCanons, iv.wholeCanons...)
					j += iv.blockCount
					continue
				}
			}
		}
		blk := newBlocks[j]
		part, ok := convertTopBlock(blk, baseURL)
		if !ok {
			part = renderSafeRawHTMLNodes(blk.nodes)
		}
		localized, err := localizePart(part)
		if err != nil {
			return PreserveResult{}, err
		}
		outParts = append(outParts, localized)
		verifyParts = append(verifyParts, strings.TrimRight(part, "\n"))
		partNewIndices = append(partNewIndices, j)
		expectedCanons = append(expectedCanons, blk.canon)
		j++
	}

	lossyConflict := false
	for i, iv := range intervals {
		if keptInterval[i] {
			continue
		}
		var baseSlice strings.Builder
		for k := range iv.blockCount {
			if k > 0 {
				baseSlice.WriteByte('\n')
			}
			baseSlice.WriteString(baseBlocks[iv.blockStart+k].html)
		}
		if hasHTMLComment(iv.renderedHTML) || HasLocalLoss(iv.wholeHTML, baseSlice.String(), baseURL) {
			lossyConflict = true
			break
		}
	}

	if len(newBlocks) == 0 {
		return PreserveResult{Body: "", OutgoingBody: "", LossyConflict: lossyConflict}, nil
	}

	verifyAssembled := func(vParts []string) bool {
		assembled := strings.Join(vParts, "\n\n") + "\n"
		rendered, rerr := MarkdownToHTML(assembled)
		if rerr != nil {
			return false
		}
		assembledBlocks, serr := splitTopBlocks(rendered, baseURL)
		if serr != nil || len(assembledBlocks) != len(expectedCanons) {
			return false
		}
		for j := range assembledBlocks {
			if assembledBlocks[j].canon != expectedCanons[j] {
				return false
			}
		}
		return true
	}

	finalVerify := verifyParts
	if !verifyAssembled(verifyParts) {
		adjusted := make([]string, len(outParts))
		copy(adjusted, outParts)
		adjustedVerify := make([]string, len(verifyParts))
		copy(adjustedVerify, verifyParts)
		changed := false
		for partIdx, j := range partNewIndices {
			if j < 0 {
				continue
			}
			blk := newBlocks[j]
			tag := singleElementTag(blk)
			if !isFusibleBlockTag(tag) {
				continue
			}
			prevSame := j > 0 && singleElementTag(newBlocks[j-1]) == tag
			nextSame := j+1 < len(newBlocks) && singleElementTag(newBlocks[j+1]) == tag
			if prevSame || nextSame {
				rawHTML := renderSafeRawHTMLNodes(blk.nodes)
				rawPart, lerr := localizePart(rawHTML)
				if lerr != nil {
					return PreserveResult{}, lerr
				}
				adjusted[partIdx] = rawPart
				adjustedVerify[partIdx] = strings.TrimRight(rawHTML, "\n")
				changed = true
			}
		}
		if changed && verifyAssembled(adjustedVerify) {
			outParts = adjusted
			finalVerify = adjustedVerify
		} else {
			return PreserveResult{Body: fullLocalized, OutgoingBody: fullOutgoing, LossyConflict: true}, nil
		}
	}

	return PreserveResult{
		Body:          strings.Join(outParts, "\n\n") + "\n",
		OutgoingBody:  strings.Join(finalVerify, "\n\n") + "\n",
		LossyConflict: lossyConflict,
	}, nil
}
