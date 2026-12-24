package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
	"github.com/youthesame/elport/internal/render"
	"github.com/youthesame/elport/internal/transclude"
)

func BodySHA256(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func ExtractPatchBody(stored map[string]any) (string, bool) {
	if stored == nil {
		return "", false
	}
	raw, exists := stored["body"]
	if !exists {
		return "", false
	}
	if raw == nil {
		return "", true
	}
	s, ok := raw.(string)
	return s, ok
}

func DocFormat(meta frontmatter.Meta) string {
	s, _ := meta.Values["format"].(string)
	return s
}

func SavedContentType(saved map[string]any) int {
	ct, ok := intField(saved, "content_type")
	if !ok {
		return 0
	}
	return ct
}

func savedBaseContentType(saved map[string]any) int {
	if ct := SavedContentType(saved); ct == 1 || ct == 2 {
		return ct
	}
	return 2
}

func pendingRemoteContentType(saved map[string]any) int {
	if ct, ok := intField(saved, "pending_remote_ct"); ok && (ct == 1 || ct == 2) {
		return ct
	}
	return 2
}

func remoteContentType(remoteDoc map[string]any) int {
	if IsHTML(remoteDoc) {
		return 1
	}
	return 2
}

func contentTypeName(ct int) string {
	if ct == 1 {
		return "html"
	}
	return "markdown"
}

func HasBase(saved map[string]any) bool {
	return saved != nil && (hasKey(saved, "remote_base") || hasKey(saved, "local_base"))
}

func ResolveEffectiveContentType(docFormat string, hasRemote, online bool, remoteCT int, saved map[string]any, entity string, eid int) (int, error) {
	switch docFormat {
	case "html":
		return 1, nil
	case "markdown":
		return 2, nil
	}
	if !hasRemote {
		return 1, nil
	}
	if !online {
		if ct := SavedContentType(saved); ct == 1 || ct == 2 {
			return ct, nil
		}
		return 1, nil
	}
	if HasBase(saved) {
		savedCT := savedBaseContentType(saved)
		if savedCT != remoteCT {
			return 0, fmt.Errorf("%s/%d mode mismatch (local base is %s, remote is %s); inspect with 'elport diff' or set 'format:' explicitly in front matter", entity, eid, contentTypeName(savedCT), contentTypeName(remoteCT))
		}
	}
	if remoteCT == 1 {
		return 1, nil
	}
	return 2, nil
}

func remoteMatchesBase(remoteBody, savedRemoteBase RemoteBody, curCT, savedCT int, baseURL string) bool {
	if curCT != savedCT {
		return false
	}
	if remoteBody == savedRemoteBase {
		return true
	}
	if curCT == 1 {
		return render.EquivHTML(string(remoteBody), string(savedRemoteBase), baseURL)
	}
	return false
}

func remoteSourcesForPlan(remoteDoc, saved map[string]any, remoteBody RemoteBody) []plan.RemoteSource {
	return []plan.RemoteSource{
		{Body: string(remoteBody), ContentType: remoteContentType(remoteDoc)},
		{Body: strField(saved, "remote_base"), ContentType: savedBaseContentType(saved)},
		{Body: strField(saved, "pending_remote"), ContentType: pendingRemoteContentType(saved)},
	}
}

func mergeUniqueStrings(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range lists {
		for _, s := range list {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func extractRemotePathsForBody(body string, contentType int, baseURL string) []string {
	if contentType != 1 {
		return transclude.BarePaths(body)
	}
	htmlPaths := transclude.BareHTMLPaths(body)
	lifted, err := render.HTMLToMarkdown(body, baseURL)
	if err != nil {
		return htmlPaths
	}
	return mergeUniqueStrings(htmlPaths, transclude.BarePaths(lifted))
}

func selectedAttachmentURLs(approved *plan.Result, urls map[string]string) []string {
	if approved == nil || len(approved.Files) == 0 {
		return nil
	}
	out := make([]string, 0, len(approved.Files))
	for _, ap := range approved.Files {
		if u := urls[ap.Path()]; u != "" {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out
}

func attachmentURLsFromRemoteBody(body string, uploads []transclude.Upload, baseURL string) []string {
	if len(uploads) == 0 || body == "" {
		return nil
	}
	byLong := make(map[string]transclude.Upload, len(uploads))
	for _, u := range uploads {
		byLong[u.LongName] = u
	}
	seen := map[string]bool{}
	var out []string
	for _, rawURL := range transclude.ExtractHTMLURLs(body) {
		kind, target, _, ok := transclude.CanonicalServerTarget(rawURL, baseURL)
		if !ok || kind != "upload" {
			continue
		}
		if u, exists := byLong[target]; exists {
			dl := transclude.DownloadURL(baseURL, u)
			if !seen[dl] {
				seen[dl] = true
				out = append(out, dl)
			}
		}
	}
	sort.Strings(out)
	return out
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func htmlPushFailureDetail(newUploads []plan.ApprovedUploadPath, narrowed bool) string {
	var done []string
	if narrowed {
		done = append(done, "permission narrowing already applied")
	}
	if len(newUploads) > 0 {
		done = append(done, fmt.Sprintf("%d upload(s) remain on the server", len(newUploads)))
	}
	if len(done) == 0 {
		return ""
	}
	return " (" + strings.Join(done, "; ") + ")"
}

func canonicalServerBase(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(strings.TrimSpace(rawURL), "/")
	}
	return transclude.CanonicalOriginKey(u) + strings.TrimRight(u.Path, "/")
}

func parseAnyEntityLinkURL(rawURL, defaultBaseURL string) (string, string, int, bool) {
	trimmed := strings.TrimSpace(html.UnescapeString(rawURL))
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", 0, false
	}
	var page, linkBase string
	if u.Scheme == "" && u.Host == "" {
		rel, ok := transclude.SameServerRelPath(u, defaultBaseURL)
		if !ok {
			return "", "", 0, false
		}
		page = rel
		linkBase = defaultBaseURL
	} else {
		for _, suffix := range []string{"/experiments.php", "/database.php"} {
			if strings.HasSuffix(u.Path, suffix) {
				page = suffix[1:]
				baseCopy := *u
				baseCopy.Path = strings.TrimSuffix(u.Path, suffix)
				baseCopy.RawPath = ""
				baseCopy.RawQuery = ""
				baseCopy.Fragment = ""
				baseCopy.RawFragment = ""
				linkBase = baseCopy.String()
				break
			}
		}
	}
	ent := ""
	switch page {
	case "experiments.php":
		ent = "experiments"
	case "database.php":
		ent = "items"
	default:
		return "", "", 0, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || q.Get("mode") != "view" {
		return "", "", 0, false
	}
	idStr := q.Get("id")
	if !isAllASCIIDigits(idStr) {
		return "", "", 0, false
	}
	id, err := strconv.Atoi(idStr)
	if err != nil || id <= 0 {
		return "", "", 0, false
	}
	return linkBase, ent, id, true
}

func resolveLocalDocEntity(fullPath string, cfg *config.Data) (string, string, int, bool) {
	info, err := os.Lstat(fullPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", "", 0, false
	}
	raw, err := os.ReadFile(fullPath)
	if err != nil || !utf8.Valid(raw) || !frontmatter.HasOpener(raw) {
		return "", "", 0, false
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	meta, _, err := frontmatter.Parse(normalized)
	if err != nil || meta.Len() == 0 || !meta.Has("id") {
		return "", "", 0, false
	}
	prof := metaProfile(meta)
	if prof == "" {
		return "", "", 0, false
	}
	targetID, err := frontmatter.ValidateID(meta.Values["id"])
	if err != nil || targetID <= 0 {
		return "", "", 0, false
	}
	wd, _ := os.Getwd()
	own, ownErr := config.Load(wd, filepath.Dir(fullPath), io.Discard)
	entity := "experiments"
	if ownErr == nil && own != nil {
		if cfgEnt, ok := own.Raw["entity"].(string); ok && cfgEnt != "" {
			entity = cfgEnt
		}
	} else if cfg != nil {
		if cfgEnt, ok := cfg.Raw["entity"].(string); ok && cfgEnt != "" {
			entity = cfgEnt
		}
	}
	if metaEnt, ok := meta.Values["entity"].(string); ok && metaEnt != "" {
		entity = metaEnt
	}
	if _, valid := EntityPages[entity]; !valid {
		return "", "", 0, false
	}
	var targetBaseURL string
	resolved := false
	if ownErr == nil && own != nil {
		if _, bu, _, berr := config.BaseTarget(own, "", prof); berr == nil {
			targetBaseURL = bu
			resolved = true
		}
	}
	if !resolved && cfg != nil {
		if _, bu, _, berr := config.BaseTarget(cfg, "", prof); berr == nil {
			targetBaseURL = bu
			resolved = true
		}
	}
	if !resolved {
		return "", "", 0, false
	}
	return targetBaseURL, entity, targetID, true
}

func matchesLocalDocTarget(docDir, rawLocalPath, wantBaseURL, wantEntity string, wantID int, cfg *config.Data) bool {
	diskPath, _, _ := strings.Cut(rawLocalPath, "#")
	if diskPath == "" {
		return false
	}
	fullPath := diskPath
	if !filepath.IsAbs(fullPath) {
		fullPath = filepath.Join(docDir, diskPath)
	}
	targetBaseURL, entity, targetID, ok := resolveLocalDocEntity(fullPath, cfg)
	return ok && targetID == wantID && entity == wantEntity && canonicalServerBase(targetBaseURL) == canonicalServerBase(wantBaseURL)
}

func foldedLocalRefKey(docDir, rawLocalPath string) string {
	diskPath, frag, hasFrag := strings.Cut(rawLocalPath, "#")
	if diskPath == "" {
		return ""
	}
	full := diskPath
	if !filepath.IsAbs(full) {
		full = filepath.Join(docDir, diskPath)
	}
	resolved := filepath.Clean(transclude.ResolveNonStrict(full))
	folded := transclude.Fold(resolved)
	if hasFrag {
		return folded + "#" + frag
	}
	return folded
}

func targetKeyForSentURL(sent, baseURL string) (string, bool) {
	if kind, target, _, ok := transclude.CanonicalServerTarget(sent, baseURL); ok {
		return kind + "|" + target, true
	}
	if linkBase, ent, id, isEntity := parseAnyEntityLinkURL(sent, baseURL); isEntity {
		return "cross_entity|" + canonicalServerBase(linkBase) + "|" + ent + "/" + strconv.Itoa(id), true
	}
	return "", false
}

func activeServerTargets(body string, contentType int, baseURL string) map[string]bool {
	out := map[string]bool{}
	if contentType == 1 {
		for _, rawURL := range transclude.ExtractHTMLURLs(body) {
			if k, ok := targetKeyForSentURL(rawURL, baseURL); ok {
				out[k] = true
			}
		}
		return out
	}
	for _, ref := range transclude.Extract(body) {
		if k, ok := targetKeyForSentURL(ref.Path, baseURL); ok {
			out[k] = true
		}
	}
	return out
}

func filterValidDocLinks(
	docLinks map[string]map[string]string,
	docDir string,
	baseURL string,
	remoteBody string,
	curCT int,
	cfg *config.Data,
) map[string]map[string]string {
	if len(docLinks) == 0 {
		return nil
	}
	active := activeServerTargets(remoteBody, curCT, baseURL)
	outLinks := make(map[string]map[string]string, len(docLinks))
	for sent, fams := range docLinks {
		if tk, ok := targetKeyForSentURL(sent, baseURL); ok && !active[tk] {
			continue
		}
		linkBase, ent, id, isEntity := parseAnyEntityLinkURL(sent, baseURL)
		if !isEntity {
			if len(fams) > 0 {
				outLinks[sent] = fams
			}
			continue
		}
		keptFams := map[string]string{}
		for fam, w := range fams {
			rawLocal := transclude.UnwrapWrittenDest(w, fam)
			if matchesLocalDocTarget(docDir, rawLocal, linkBase, ent, id, cfg) {
				keptFams[fam] = w
			}
		}
		if len(keptFams) > 0 {
			outLinks[sent] = keptFams
		}
	}
	if len(outLinks) == 0 {
		return nil
	}
	return outLinks
}

func buildReservedCleanPaths(allRemoteRaw []string, explicitAttachments []string, docDir string) map[string]bool {
	reserved := map[string]bool{}
	for _, raw := range allRemoteRaw {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || transclude.HasScheme(trimmed) {
			continue
		}
		diskPath, _, _ := strings.Cut(trimmed, "#")
		diskPath = filepath.FromSlash(strings.TrimSpace(diskPath))
		if fk := foldedLocalRefKey(docDir, diskPath); fk != "" {
			reserved[fk] = true
		}
	}
	for p := range transclude.ResolveLocalPaths(allRemoteRaw, docDir, nil) {
		if fk := foldedLocalRefKey(docDir, p); fk != "" {
			reserved[fk] = true
		}
	}
	for _, att := range explicitAttachments {
		trimmed := strings.TrimSpace(att)
		if trimmed == "" {
			continue
		}
		if fk := foldedLocalRefKey(docDir, filepath.FromSlash(trimmed)); fk != "" {
			delete(reserved, fk)
		}
	}
	return reserved
}

func makeRelinkAllowTarget(
	docDir, baseURL string,
	cfg *config.Data,
	uploads []transclude.Upload,
	reservedUploadPaths map[string]bool,
	reservedEntityPaths map[string]bool,
) func(kind, target, rawLocalPath string) bool {
	byLong := make(map[string]transclude.Upload, len(uploads))
	for _, u := range uploads {
		byLong[u.LongName] = u
	}
	return func(kind, target, rawLocalPath string) bool {
		diskPath, _, _ := strings.Cut(rawLocalPath, "#")
		fk := foldedLocalRefKey(docDir, diskPath)
		if kind == "entity" {
			if fk != "" && reservedEntityPaths[fk] {
				return false
			}
			ent, idStr, ok := strings.Cut(target, "/")
			if !ok {
				return false
			}
			id, err := strconv.Atoi(idStr)
			if err != nil || id <= 0 {
				return false
			}
			return matchesLocalDocTarget(docDir, rawLocalPath, baseURL, ent, id, cfg)
		}
		if kind != "upload" {
			return false
		}
		if fk != "" && reservedUploadPaths[fk] {
			return false
		}
		u, ok := byLong[target]
		if !ok {
			return false
		}
		wantHash := RemoteSHA256(u)
		if wantHash == "" {
			return false
		}
		fullPath := rawLocalPath
		if !filepath.IsAbs(fullPath) {
			fullPath = filepath.Join(docDir, rawLocalPath)
		}
		info, err := os.Lstat(fullPath)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false
		}
		gotHash, err := SHA256File(fullPath)
		return err == nil && gotHash == wantHash
	}
}

func resolveCurrentOutgoing(
	localBody string,
	docDir string,
	reservedUploads map[string]bool,
	reservedEntities map[string]bool,
	uploads []transclude.Upload,
	placedUploads []transclude.Upload,
	cfg *config.Data,
	baseURL string,
) string {
	if strings.TrimSpace(localBody) == "" {
		return localBody
	}
	refs := transclude.PlanHTMLBestEffort(localBody, docDir, ignoreLayers(cfg))
	if len(refs) == 0 {
		return localBody
	}
	index := IndexUploads(uploads)
	placedByFolded := make(map[string]transclude.Upload, len(placedUploads))
	for _, u := range placedUploads {
		if fk := foldedLocalRefKey(docDir, transclude.UploadName(u)); fk != "" {
			placedByFolded[fk] = u
		}
	}
	urls := map[string]string{}
	for i := range refs {
		ref := &refs[i]
		if ref.Doc != "" {
			if fk := foldedLocalRefKey(docDir, ref.Doc); fk != "" && reservedEntities[fk] {
				continue
			}
			if _, done := urls[ref.Doc]; !done {
				if tb, ent, tid, ok := resolveLocalDocEntity(ref.Doc, cfg); ok {
					urls[ref.Doc] = EntityURL(tb, ent, tid)
				}
			}
			continue
		}
		if ref.File != "" {
			fk := foldedLocalRefKey(docDir, ref.File)
			if fk != "" && reservedUploads[fk] {
				continue
			}
			if _, done := urls[ref.File]; !done {
				if matched, ok := index.Match(ref.File); ok {
					urls[ref.File] = transclude.DownloadURL(baseURL, matched)
				} else if u, isPlaced := placedByFolded[fk]; isPlaced {
					urls[ref.File] = transclude.DownloadURL(baseURL, u)
				}
			}
			continue
		}
		if ref.Path == "" || strings.HasPrefix(ref.Path, "#") || strings.Contains(ref.Path, "?") || transclude.HasScheme(ref.Path) {
			continue
		}
		diskPath, _, hasFrag := strings.Cut(ref.Path, "#")
		if hasFrag || diskPath == "" {
			continue
		}
		full := filepath.FromSlash(diskPath)
		if !filepath.IsAbs(full) {
			full = filepath.Join(docDir, full)
		}
		fk := foldedLocalRefKey(docDir, full)
		if fk == "" || reservedUploads[fk] || transclude.ExposesHidden(docDir, diskPath, full) {
			continue
		}
		if u, isPlaced := placedByFolded[fk]; isPlaced {
			ref.File = full
			urls[full] = transclude.DownloadURL(baseURL, u)
		}
	}
	return transclude.ReplaceSpans(localBody, refs, urls)
}

type liftedResult struct {
	source        string
	outgoing      string
	fullSource    string
	fullOutgoing  string
	used          []transclude.Upload
	remotePaths   []string
	validDocLinks map[string]map[string]string
	lossyConflict bool
}

func liftRemoteForSync(
	remoteBody RemoteBody,
	curCT int,
	saved map[string]any,
	uploads []transclude.Upload,
	docDir string,
	baseURL string,
	allowPreserving bool,
	cfg *config.Data,
	explicitAttachments []string,
) (liftedResult, error) {
	revUploads := ReversibleUploads(uploads)
	written := filterValidDocLinks(savedDocLinks(saved), docDir, baseURL, string(remoteBody), curCT, cfg)

	priorRemoteRaw := rememberRemotePathsForSources(
		saved,
		baseURL,
		nil,
		plan.RemoteSource{Body: strField(saved, "remote_base"), ContentType: savedBaseContentType(saved)},
		plan.RemoteSource{Body: strField(saved, "pending_remote"), ContentType: pendingRemoteContentType(saved)},
	)

	if curCT != 1 {
		rp := transclude.BarePaths(string(remoteBody))
		allRaw := mergeUniqueStrings(priorRemoteRaw, rp)
		reservedUploads := buildReservedCleanPaths(allRaw, explicitAttachments, docDir)
		reservedEntities := buildReservedCleanPaths(allRaw, nil, docDir)
		allowTarget := makeRelinkAllowTarget(docDir, baseURL, cfg, revUploads, reservedUploads, reservedEntities)
		allowUpload := func(u transclude.Upload) bool {
			fk := foldedLocalRefKey(docDir, transclude.UploadName(u))
			return fk == "" || !reservedUploads[fk]
		}
		relinked := transclude.RelinkTargets(string(remoteBody), written, baseURL, allowTarget)
		src, used := transclude.ReverseAllowed(relinked, revUploads, baseURL, allowUpload)
		return liftedResult{
			source:        src,
			outgoing:      string(remoteBody),
			fullSource:    src,
			fullOutgoing:  string(remoteBody),
			used:          used,
			remotePaths:   rp,
			validDocLinks: written,
		}, nil
	}

	htmlPaths := transclude.BareHTMLPaths(string(remoteBody))
	fullServerMD, err := render.HTMLToMarkdown(string(remoteBody), baseURL)
	if err != nil {
		return liftedResult{}, err
	}
	rp := mergeUniqueStrings(htmlPaths, transclude.BarePaths(fullServerMD))
	allRaw := mergeUniqueStrings(priorRemoteRaw, rp)
	reservedUploads := buildReservedCleanPaths(allRaw, explicitAttachments, docDir)
	reservedEntities := buildReservedCleanPaths(allRaw, nil, docDir)
	allowTarget := makeRelinkAllowTarget(docDir, baseURL, cfg, revUploads, reservedUploads, reservedEntities)
	allowUpload := func(u transclude.Upload) bool {
		fk := foldedLocalRefKey(docDir, transclude.UploadName(u))
		return fk == "" || !reservedUploads[fk]
	}
	localize := func(mdServerURLs string) (string, []transclude.Upload) {
		relinked := transclude.RelinkTargets(mdServerURLs, written, baseURL, allowTarget)
		return transclude.ReverseAllowed(relinked, revUploads, baseURL, allowUpload)
	}
	fullSrc, fullUsed := localize(fullServerMD)

	if !allowPreserving || !HasBase(saved) || savedBaseContentType(saved) != 1 {
		return liftedResult{
			source:        fullSrc,
			outgoing:      fullServerMD,
			fullSource:    fullSrc,
			fullOutgoing:  fullServerMD,
			used:          fullUsed,
			remotePaths:   rp,
			validDocLinks: written,
		}, nil
	}

	localizeBlock := func(blockServerMD string) (string, error) {
		src, _ := localize(blockServerMD)
		return src, nil
	}

	localBase := strField(saved, "local_base")
	currentOutgoing := resolveCurrentOutgoing(localBase, docDir, reservedUploads, reservedEntities, uploads, fullUsed, cfg, baseURL)
	outgoingBase := strField(saved, "outgoing_base")
	if !hasKey(saved, "outgoing_base") {
		outgoingBase = currentOutgoing
	}

	pres, err := render.HTMLToMarkdownPreservingBases(
		localBase,
		outgoingBase,
		currentOutgoing,
		strField(saved, "remote_base"),
		string(remoteBody),
		baseURL,
		localizeBlock,
		fullSrc,
		fullServerMD,
		true,
	)
	if err != nil {
		return liftedResult{}, err
	}
	return liftedResult{
		source:        pres.Body,
		outgoing:      pres.OutgoingBody,
		fullSource:    fullSrc,
		fullOutgoing:  fullServerMD,
		used:          fullUsed,
		remotePaths:   rp,
		validDocLinks: written,
		lossyConflict: pres.LossyConflict,
	}, nil
}

type adoptionResult struct {
	outgoingBase   string
	docLinks       map[string]map[string]string
	attachmentURLs []string
}

func tryAdoptNoBase(
	doc *Document,
	targetCT int,
	curCT int,
	remoteDoc map[string]any,
	saved map[string]any,
	uploads []transclude.Upload,
	cfg *config.Data,
	baseURL string,
	workDir string,
) *adoptionResult {
	if !doc.HasID || HasBase(saved) || curCT != targetCT || strings.TrimSpace(string(doc.Body)) == "" {
		return nil
	}
	docDir := filepath.Dir(doc.Path)
	ignore := ignoreLayers(cfg)
	var (
		localPlan *plan.LocalResult
		err       error
	)
	if targetCT == 1 {
		localPlan, err = plan.LocalCandidatesHTML(string(doc.Body), docDir, ignore, metaAttachments(doc.Meta), io.Discard)
	} else {
		localPlan, err = plan.LocalCandidates(string(doc.Body), docDir, ignore, metaAttachments(doc.Meta), io.Discard)
	}
	if err != nil {
		return nil
	}
	remoteBody := RemoteBody(strField(remoteDoc, "body"))
	extraPaths := extractRemotePathsForBody(string(remoteBody), curCT, baseURL)
	allRemotePaths := mergeUniqueStrings(savedStringList(saved, "remote_paths"), extraPaths)
	approved, err := plan.ApproveFromLocalSources(localPlan, docDir, ignore, remoteSourcesForPlan(remoteDoc, saved, remoteBody), allRemotePaths, io.Discard)
	if err != nil {
		return nil
	}
	index := IndexUploads(uploads)
	urls := map[string]string{}
	for _, ref := range approved.Refs {
		if ref.File == "" {
			continue
		}
		if _, done := urls[ref.File]; done {
			continue
		}
		matched, ok := index.Match(ref.File)
		if !ok {
			return nil
		}
		urls[ref.File] = transclude.DownloadURL(baseURL, matched)
	}
	linkURLs, _, err := resolveDocumentLinks(approved.Refs, workDir, io.Discard)
	if err != nil {
		return nil
	}
	for k, v := range linkURLs {
		urls[k] = v
	}
	outgoing := transclude.ReplaceSpans(string(doc.Body), approved.Refs, urls)
	if targetCT == 1 {
		rendered, err := render.MarkdownToHTML(outgoing)
		if err != nil || !render.EquivHTML(rendered, string(remoteBody), baseURL) {
			return nil
		}
	} else if outgoing != string(remoteBody) {
		return nil
	}
	for _, ap := range approved.Files {
		if _, exists := urls[ap.Path()]; !exists {
			if matched, ok := index.Match(ap.Path()); ok {
				urls[ap.Path()] = transclude.DownloadURL(baseURL, matched)
			}
		}
	}
	return &adoptionResult{
		outgoingBase:   outgoing,
		docLinks:       writtenLinks(approved.Refs, string(doc.Body), urls),
		attachmentURLs: selectedAttachmentURLs(approved, urls),
	}
}
