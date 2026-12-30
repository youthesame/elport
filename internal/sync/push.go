package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
	"github.com/youthesame/elport/internal/render"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/transclude"
)

type PushOptions struct {
	Profile   string
	DryRun    bool
	Force     bool
	AssumeYes bool
	Confirm   func(ctx context.Context, question string) (bool, error)
	WorkDir   string
}

type docLinkTarget struct {
	baseURL string
	entity  string
	id      int
}

func resolveLocalEntityMeta(fullPath, displayPath string, meta frontmatter.Meta, workDir string, fallbackCfg *config.Data, stderr io.Writer) (docLinkTarget, error) {
	wd := workDir
	if wd == "" {
		wd, _ = os.Getwd()
	}
	own, err := config.Load(wd, filepath.Dir(fullPath), stderr)
	if err != nil && fallbackCfg == nil {
		return docLinkTarget{}, err
	}
	cfgForEntity := own
	if err != nil || cfgForEntity == nil {
		cfgForEntity = fallbackCfg
	}
	entity := "experiments"
	if cfgForEntity != nil {
		if cfgEnt, ok := cfgForEntity.Raw["entity"].(string); ok && cfgEnt != "" {
			entity = cfgEnt
		}
	}
	if metaEnt, ok := meta.Values["entity"].(string); ok && metaEnt != "" {
		entity = metaEnt
	}
	if _, valid := EntityPages[entity]; !valid {
		return docLinkTarget{}, fmt.Errorf("linked document has an invalid entity: %s", displayPath)
	}
	prof := metaProfile(meta)
	var (
		baseURL string
		baseErr error
	)
	if err == nil && own != nil {
		_, baseURL, _, baseErr = config.BaseTarget(own, "", prof)
	} else {
		baseErr = err
	}
	if baseErr != nil && fallbackCfg != nil {
		_, baseURL, _, baseErr = config.BaseTarget(fallbackCfg, "", prof)
	}
	if baseErr != nil {
		return docLinkTarget{}, baseErr
	}
	targetID, err := frontmatter.ValidateID(meta.Values["id"])
	if err != nil {
		return docLinkTarget{}, err
	}
	return docLinkTarget{
		baseURL: strings.TrimRight(baseURL, "/"),
		entity:  entity,
		id:      targetID,
	}, nil
}

func resolveDocumentLinks(refs []transclude.Reference, workDir string, stderr io.Writer) (map[string]string, []docLinkTarget, error) {
	urls := map[string]string{}
	var targets []docLinkTarget
	wd := workDir
	if wd == "" {
		wd, _ = os.Getwd()
	}
	for _, ref := range refs {
		if ref.Doc == "" {
			continue
		}
		raw, err := os.ReadFile(ref.Doc)
		if err != nil {
			return nil, nil, err
		}
		normalized := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
		meta, _, err := frontmatter.Parse(normalized)
		if err != nil {
			return nil, nil, err
		}
		target, err := resolveLocalEntityMeta(ref.Doc, ref.Path, meta, wd, nil, stderr)
		if err != nil {
			return nil, nil, err
		}
		urls[ref.Doc] = EntityURL(target.baseURL, target.entity, target.id)
		targets = append(targets, target)
	}
	return urls, targets, nil
}

func writtenLinks(refs []transclude.Reference, body string, urls map[string]string) map[string]map[string]string {
	record := map[string]map[string]string{}
	for _, ref := range refs {
		target := ref.File
		if target == "" {
			target = ref.Doc
		}
		if target == "" {
			continue
		}
		family := "markdown"
		if ref.Kind == "html" {
			family = "html"
		}
		sent := urls[target] + ref.Fragment
		if record[sent] == nil {
			record[sent] = map[string]string{}
		}
		record[sent][family] = body[ref.Start:ref.End]
	}
	return record
}

func confirmPrompt(ctx context.Context, what, detail, question string, opts PushOptions) error {
	if opts.AssumeYes {
		return nil
	}
	if opts.Confirm == nil {
		return fmt.Errorf("%s requires confirmation (%s); re-run with --yes only if that is intended", what, detail)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ok, err := opts.Confirm(ctx, question)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s cancelled", what)
	}
	return nil
}

func confirmLargeUploads(ctx context.Context, paths []plan.ApprovedUploadPath, opts PushOptions) error {
	var large []string
	for _, ap := range paths {
		info, err := os.Stat(ap.Path())
		if err != nil {
			return err
		}
		if info.Size() > LargeUploadBytes {
			large = append(large, fmt.Sprintf("%s (%d bytes)", filepath.Base(ap.Path()), info.Size()))
		}
	}
	if len(large) == 0 {
		return nil
	}
	names := strings.Join(large, ", ")
	return confirmPrompt(ctx, "large upload", names, fmt.Sprintf("upload large file(s) %s?", names), opts)
}

func confirmPermissionWidening(ctx context.Context, changes []PermissionChange, opts PushOptions) error {
	var parts []string
	for _, ch := range changes {
		if ch.Target >= 40 && ch.Target > ch.Current {
			parts = append(parts, fmt.Sprintf("%s → %s (%s)", ch.Field, ch.Keyword, permissionAudiences[ch.Keyword]))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	summary := strings.Join(parts, ", ")
	return confirmPrompt(ctx, "permission widening", summary, fmt.Sprintf("%s: leave the team?", summary), opts)
}

func hasIndividualGrants(remoteDoc map[string]any, field string) bool {
	raw, ok := remoteDoc["can"+field]
	if !ok || raw == nil {
		return false
	}
	var grants map[string]any
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return false
		}
		if err := json.Unmarshal([]byte(v), &grants); err != nil {
			return false
		}
	case map[string]any:
		grants = v
	default:
		return false
	}
	for _, k := range []string{"teams", "users", "teamgroups"} {
		if list, ok := grants[k].([]any); ok && len(list) > 0 {
			return true
		}
	}
	return false
}

func warnPermissionNarrowing(docPath string, changes []PermissionChange, remoteDoc map[string]any, stderr io.Writer) {
	if stderr == nil {
		return
	}
	for _, ch := range changes {
		if ch.Target <= 20 && hasIndividualGrants(remoteDoc, ch.Field) {
			_, _ = fmt.Fprintf(stderr, "warning: %s declares %s: %s but individual grants remain (managed in the Web UI); effective access is wider\n", filepath.Base(docPath), ch.Field, ch.Keyword)
		}
	}
}

func uploadMapComplete(m map[string]any) bool {
	if m == nil {
		return false
	}
	_, hasLong := m["long_name"]
	_, hasReal := m["real_name"]
	_, hasStorage := m["storage"]
	return hasLong && hasReal && hasStorage
}

func completeUploads(ctx context.Context, remote *Remote, rawUploaded map[string]map[string]any) (map[string]transclude.Upload, error) {
	if len(rawUploaded) == 0 {
		return map[string]transclude.Upload{}, nil
	}
	allComplete := true
	for _, m := range rawUploaded {
		if !uploadMapComplete(m) {
			allComplete = false
			break
		}
	}
	var listedByID map[string]transclude.Upload
	if !allComplete {
		listed, err := remote.Uploads(ctx, nil)
		if err != nil {
			return nil, err
		}
		listedByID = make(map[string]transclude.Upload, len(listed))
		for _, u := range listed {
			listedByID[strconv.Itoa(u.ID)] = u
		}
	}
	result := make(map[string]transclude.Upload, len(rawUploaded))
	for absPath, m := range rawUploaded {
		if uploadMapComplete(m) {
			result[absPath] = uploadFromMap(m)
			continue
		}
		idStr := strField(m, "id")
		found, ok := listedByID[idStr]
		if !ok {
			return nil, errors.New("uploaded file metadata could not be retrieved")
		}
		result[absPath] = found
	}
	return result, nil
}

func checkUnresolvedMergeMarkers(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "<<<<<<< ") || strings.HasPrefix(line, ">>>>>>> ") {
			return true
		}
	}
	return false
}

func sameIdentityVal(a, b any) bool {
	if a == nil || b == nil {
		return false
	}
	if ia, oka := anyToInt(a); oka {
		if ib, okb := anyToInt(b); okb {
			return ia == ib
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func isTeamAdminFor(identity map[string]any, teamVal any) bool {
	if identity == nil || teamVal == nil {
		return false
	}
	rawTeams, ok := identity["teams"].([]any)
	if !ok {
		return false
	}
	for _, item := range rawTeams {
		tm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if sameIdentityVal(tm["id"], teamVal) && truthyField(tm, "is_admin") {
			return true
		}
	}
	return false
}

type pushMetadata struct {
	edited      map[string]any
	remoteDoc   map[string]any
	remoteMeta  map[string]any
	categoryID  int
	hasCategory bool
	statusID    int
	hasStatus   bool
	permChanges []PermissionChange
}

type pushRun struct {
	api             API
	doc             *Document
	meta            frontmatter.Meta
	metaBase        map[string]any
	remote          *Remote
	remoteDoc       map[string]any
	remoteBody      RemoteBody
	curCT           int
	targetCT        int
	initialCT       int
	saved           *savedState
	pm              *pushMetadata
	up              *uploadPlan
	uploads         []transclude.Upload
	uploadsLoaded   bool
	linkURLs        map[string]string
	linkTargets     []docLinkTarget
	cfg             *config.Data
	opts            PushOptions
	baseURL         string
	resolvedProfile string
	stdout          io.Writer
	stderr          io.Writer
	isNew           bool
	pendingCreate   bool
	adopted         bool
	remoteUnchanged bool
	modeSwitching   bool
}

func (p *pushRun) ensureUploads(ctx context.Context) ([]transclude.Upload, error) {
	if !p.uploadsLoaded && p.remote != nil {
		uploads, err := p.remote.Uploads(ctx, p.remoteDoc)
		if err != nil {
			return nil, err
		}
		p.uploads = uploads
		p.uploadsLoaded = true
	}
	return p.uploads, nil
}

func (p *pushRun) resolveMetadata(ctx context.Context) error {
	edited := editedMeta(p.meta, p.saved)
	team := p.remoteDoc["team"]
	teamMissing := team == nil || fmt.Sprint(team) == "" || fmt.Sprint(team) == "0"
	identity := map[string]any{}
	var err error
	if (teamMissing && (edited["category"] != nil || edited["status"] != nil)) ||
		edited["read"] != nil || edited["write"] != nil {
		identity, err = p.api.Me(ctx)
		if err != nil {
			return err
		}
	}
	if teamMissing {
		team = identity["team"]
	}

	var categoryID int
	hasCategory := false
	if rawCat, ok := edited["category"]; ok && rawCat != nil {
		entries, err := p.api.Categories(ctx, team, p.doc.Entity)
		if err != nil {
			return err
		}
		categoryID, err = resolveCatalogID(entries, rawCat, "category")
		if err != nil {
			return err
		}
		hasCategory = true
	}

	var statusID int
	hasStatus := false
	if rawStat, ok := edited["status"]; ok && rawStat != nil {
		entries, err := p.api.Statuses(ctx, team, p.doc.Entity)
		if err != nil {
			return err
		}
		statusID, err = resolveCatalogID(entries, rawStat, "status")
		if err != nil {
			return err
		}
		hasStatus = true
	}

	permChanges := PermissionChanges(edited, p.remoteDoc, identity, p.doc.HasID)
	isOwner := sameIdentityVal(p.remoteDoc["userid"], identity["userid"])
	isTeamAdmin := isTeamAdminFor(identity, p.remoteDoc["team"])
	for _, ch := range permChanges {
		if ch.Target != ch.Current && (truthyField(p.remoteDoc, "can"+ch.Field+"_is_immutable") || truthyField(p.remoteDoc, "can"+ch.Field+"_base_is_immutable")) {
			return fmt.Errorf("%s permission is locked on this entity (admin-set); remove '%s:' or ask an admin", ch.Field, ch.Field)
		}
		if ch.Target == frontmatter.PermissionLevels["owner"] && ch.Target < ch.Current && p.doc.HasID && !isOwner {
			return fmt.Errorf("%s: owner would revoke your own access (you are not the entity owner); use 'team' or ask the owner", ch.Field)
		}
		if ch.Target == frontmatter.PermissionLevels["owner+admin"] && ch.Target < ch.Current && p.doc.HasID && !(isOwner || isTeamAdmin) {
			return fmt.Errorf("%s: owner+admin would revoke your own access (you are not an owner or admin of this team); use 'team' or ask an admin", ch.Field)
		}
	}

	p.pm = &pushMetadata{
		edited:      edited,
		remoteDoc:   p.remoteDoc,
		remoteMeta:  remoteMeta(p.remoteDoc),
		categoryID:  categoryID,
		hasCategory: hasCategory,
		statusID:    statusID,
		hasStatus:   hasStatus,
		permChanges: permChanges,
	}
	return nil
}

func (m *pushMetadata) matchesRemote() bool {
	resolved := map[string]any{}
	if m.hasCategory {
		resolved["category"] = m.categoryID
	}
	if m.hasStatus {
		resolved["status"] = m.statusID
	}
	if len(diffMetaKeys(m.edited, resolved, m.remoteDoc, m.remoteMeta, true)) > 0 {
		return false
	}
	for _, ch := range m.permChanges {
		if ch.Target != ch.Current {
			return false
		}
	}
	return true
}

func (m *pushMetadata) narrowingPayload() map[string]any {
	narrowing := map[string]any{}
	for _, ch := range m.permChanges {
		if ch.Target < ch.Current {
			narrowing["can"+ch.Field+"_base"] = ch.Target
		}
	}
	return narrowing
}

func (m *pushMetadata) patchPayload(sent string, targetCT int) map[string]any {
	payload := map[string]any{
		"body":         sent,
		"content_type": targetCT,
	}
	if title := strField(m.edited, "title"); title != "" {
		payload["title"] = title
	}
	if date := strField(m.edited, "date"); date != "" {
		payload["date"] = date
	}
	if m.hasCategory {
		payload["category"] = m.categoryID
	}
	if m.hasStatus {
		payload["status"] = m.statusID
	}
	for _, ch := range m.permChanges {
		if ch.Target != ch.Current {
			payload["can"+ch.Field+"_base"] = ch.Target
		}
	}
	return payload
}

func (m *pushMetadata) payloadMatchesRemote(payload map[string]any) bool {
	for k, v := range payload {
		if k == "body" {
			continue
		}
		if !metaFieldMatchesRemote(k, m.edited[k], v, m.remoteDoc, m.remoteMeta) {
			return false
		}
	}
	return true
}

func (m *pushMetadata) dateDiffers(hasID bool) (string, bool) {
	date := strField(m.edited, "date")
	if date == "" {
		return "", false
	}
	if !hasID || !metaFieldMatchesRemote("date", date, nil, m.remoteDoc, m.remoteMeta) {
		return date, true
	}
	return "", false
}

func (p *pushRun) writeDryRun(ctx context.Context) {
	parts := make([]string, 0, 1+len(p.up.approved.Files))
	parts = append(parts, "Upload plan:")
	for _, ap := range p.up.approved.Files {
		parts = append(parts, filepath.Base(ap.Path()))
	}
	_, _ = fmt.Fprintln(p.stdout, strings.Join(parts, "\n  "))
	if p.modeSwitching {
		_, _ = fmt.Fprintf(p.stdout, "format: %s → %s\n", contentTypeName(p.curCT), contentTypeName(p.targetCT))
	}
	if len(p.pm.permChanges) > 0 {
		planned := make([]string, len(p.pm.permChanges))
		for i, ch := range p.pm.permChanges {
			planned[i] = fmt.Sprintf("%s→%s", ch.Field, ch.Keyword)
		}
		_, _ = fmt.Fprintf(p.stdout, "permissions: %s\n", strings.Join(planned, ", "))
	}
	if title := strField(p.pm.edited, "title"); title != "" {
		_, _ = fmt.Fprintf(p.stdout, "title: %s\n", title)
	}
	if date, ok := p.pm.dateDiffers(p.doc.HasID); ok {
		_, _ = fmt.Fprintf(p.stdout, "date: %s\n", date)
	}
	if p.pm.hasCategory {
		_, _ = fmt.Fprintf(p.stdout, "category: %d\n", p.pm.categoryID)
	}
	if rawStat, ok := p.pm.edited["status"]; ok && rawStat != nil {
		_, _ = fmt.Fprintf(p.stdout, "status: %v\n", rawStat)
	}
	if newTags := newMetaTags(p.meta, p.pm.remoteDoc); len(newTags) > 0 {
		_, _ = fmt.Fprintf(p.stdout, "tags +: %s\n", strings.Join(newTags, ", "))
	}
	for _, ref := range p.up.approved.Refs {
		if ref.File == "" {
			continue
		}
		var target string
		if u, ok := p.up.reused[ref.File]; ok {
			target = transclude.DownloadURL(p.baseURL, u)
		} else {
			target = "UPLOAD_PENDING:" + filepath.Base(ref.File)
		}
		target += ref.Fragment
		_, _ = fmt.Fprintf(p.stdout, "%s -> %s\n", ref.Path, target)
	}
	for _, ref := range p.up.approved.Refs {
		if ref.Doc != "" {
			_, _ = fmt.Fprintf(p.stdout, "%s -> %s%s\n", ref.Path, p.linkURLs[ref.Doc], ref.Fragment)
		}
	}
	if p.targetCT != 1 {
		WarnRawHTMLOnV6(ctx, p.api, string(p.doc.Body), p.stderr)
	}
}

func (p *pushRun) createRemoteEntity(ctx context.Context) (func(), error) {
	title := strField(p.meta.Values, "title")
	if title == "" {
		title = PathStem(filepath.Base(p.doc.Path))
	}
	created, err := p.api.Create(ctx, p.doc.Entity, title, p.targetCT)
	if err != nil {
		return nil, err
	}
	eid, err := frontmatter.ParseServerID(created["id"])
	if err != nil {
		return nil, err
	}
	unlockNew, err := state.Lock(p.baseURL, p.doc.Entity, strconv.Itoa(eid))
	if err != nil {
		return nil, err
	}
	if err := MarkCreated(p.baseURL, p.doc.Entity, eid, p.doc.Path, p.targetCT); err != nil {
		unlockNew()
		return nil, fmt.Errorf("created %s/%d, but failed to save local state: %w", p.doc.Entity, eid, err)
	}
	p.meta.Set("id", eid)
	p.meta.Set("entity", p.doc.Entity)
	p.meta.Set("profile", p.resolvedProfile)
	if verifyDocUnchanged(p.doc.Path, p.doc.raw, "push") != nil {
		unlockNew()
		return nil, fmt.Errorf("created %s/%d, but %s changed during push, so the id was not written to it", p.doc.Entity, eid, filepath.Base(p.doc.Path))
	}
	if err := AtomicWriteDoc(p.doc.Path, frontmatter.Render(p.meta, p.doc.rawBody)); err != nil {
		unlockNew()
		return nil, fmt.Errorf("created %s/%d, but failed to write %s: %w", p.doc.Entity, eid, filepath.Base(p.doc.Path), err)
	}
	p.doc.ID = eid
	p.doc.HasID = true
	p.remote = &Remote{API: p.api, Entity: p.doc.Entity, ID: eid, BaseURL: p.baseURL}
	return unlockNew, nil
}

func (p *pushRun) checkPreWrite(ctx context.Context, doneUploads []plan.ApprovedUploadPath, didNarrow bool) error {
	latest, err := p.remote.Get(ctx)
	if err != nil {
		return err
	}
	detail := htmlPushFailureDetail(doneUploads, didNarrow)
	if truthyField(latest, "locked") {
		return fmt.Errorf("%s/%d is locked; unlock it in the Web UI to push (--force does not override a lock)%s", p.doc.Entity, p.remote.ID, detail)
	}
	latestBody := RemoteBody(strField(latest, "body"))
	latestCT := remoteContentType(latest)
	if latestCT != p.initialCT {
		return fmt.Errorf("remote mode changed before body update%s", detail)
	}
	if latestBody != p.remoteBody {
		if p.saved.hasBase() {
			latestUploads, err := p.remote.Uploads(ctx, latest)
			if err != nil {
				return err
			}
			return raiseConflict(ctx, p.doc.Path, p.doc.Meta, latestBody, latestCT, p.saved, latestUploads, p.remote, p.cfg, "remote changed before body update; body was not updated"+detail, p.stderr)
		}
		return fmt.Errorf("remote changed before body update%s", detail)
	}
	return nil
}

func (p *pushRun) syncEntityLinks(ctx context.Context, record *savedState) (int, error) {
	seen := make(map[entityLink]bool, len(record.Links))
	for _, link := range record.Links {
		seen[link] = true
	}
	normBase := strings.TrimRight(p.baseURL, "/")
	added := 0
	for _, lt := range p.linkTargets {
		if lt.baseURL != normBase || (lt.entity == p.doc.Entity && lt.id == p.doc.ID) {
			continue
		}
		link := entityLink{entity: lt.entity, id: lt.id}
		if seen[link] {
			continue
		}
		if err := p.api.AddLink(ctx, p.doc.Entity, p.doc.ID, lt.entity, lt.id); err != nil {
			return added, err
		}
		seen[link] = true
		record.Links = append(record.Links, link)
		added++
		if err := saveState(p.baseURL, p.doc.Entity, p.doc.ID, p.doc.Path, record); err != nil {
			return added, err
		}
	}
	return added, nil
}

type pushReport struct {
	newLinks  int
	dateValue string
	shareURL  string
}

func (p *pushRun) writeReport(r pushReport) string {
	title := strField(p.meta.Values, "title")
	if title == "" {
		title = PathStem(filepath.Base(p.doc.Path))
	}
	bodyChanged := !p.adopted && (!p.saved.hasBase() || p.saved.baseContentType() != p.targetCT || p.doc.Body != p.saved.localBase() || !p.remoteUnchanged || p.curCT != p.targetCT)
	newCount := len(p.up.newUploads)
	reusedCount := len(p.up.approved.Files) - newCount
	modeLabel := contentTypeName(p.targetCT)
	_, _ = fmt.Fprintf(p.stdout, "pushed %s/%d: %s\n", p.doc.Entity, p.doc.ID, title)
	if p.isNew {
		_, _ = fmt.Fprintf(p.stdout, "  created (id: %d written to %s)\n", p.doc.ID, filepath.Base(p.doc.Path))
	}
	if bodyChanged {
		_, _ = fmt.Fprintf(p.stdout, "  body updated (%s)\n", modeLabel)
	} else {
		_, _ = fmt.Fprintf(p.stdout, "  body unchanged (%s)\n", modeLabel)
	}
	named := ""
	if newCount > 0 {
		newBaseNames := make([]string, newCount)
		for i, ap := range p.up.newUploads {
			newBaseNames[i] = filepath.Base(ap.Path())
		}
		named = fmt.Sprintf(" (%s)", strings.Join(newBaseNames, ", "))
	}
	_, _ = fmt.Fprintf(p.stdout, "  uploads: %d reused, %d new%s\n", reusedCount, newCount, named)
	if r.newLinks > 0 {
		_, _ = fmt.Fprintf(p.stdout, "  links: %d new\n", r.newLinks)
	}
	if len(p.pm.permChanges) > 0 {
		applied := make([]string, len(p.pm.permChanges))
		for i, ch := range p.pm.permChanges {
			applied[i] = fmt.Sprintf("%s=%s", ch.Field, ch.Keyword)
		}
		_, _ = fmt.Fprintf(p.stdout, "  permissions: %s\n", strings.Join(applied, " "))
	}
	if r.dateValue != "" {
		_, _ = fmt.Fprintf(p.stdout, "  date: %s\n", r.dateValue)
	}
	if r.shareURL != "" {
		_, _ = fmt.Fprintf(p.stdout, "  → %s\n", r.shareURL)
	}
	var details []string
	if p.isNew {
		details = append(details, "created")
	}
	if bodyChanged {
		details = append(details, "body updated")
	} else {
		details = append(details, "body unchanged")
	}
	if newCount > 0 {
		details = append(details, fmt.Sprintf("%d new upload(s)", newCount))
	}
	if r.newLinks > 0 {
		details = append(details, fmt.Sprintf("%d new link(s)", r.newLinks))
	}
	return fmt.Sprintf("pushed (%s)", strings.Join(details, ", "))
}

func checkPushLocal(doc *Document, force bool) error {
	if force {
		return nil
	}
	if checkUnresolvedMergeMarkers(string(doc.Body)) {
		return fmt.Errorf("unresolved merge markers in %s; resolve them or use --force", doc.Path)
	}
	if strings.TrimSpace(string(doc.Body)) == "" {
		return errors.New("refusing to push an empty body; use --force to overwrite with an empty body")
	}
	return nil
}

func normalizePushMeta(orig frontmatter.Meta) frontmatter.Meta {
	meta := orig.Clone()
	for _, key := range []string{"entity", "category", "status"} {
		if v, exists := meta.Values[key]; exists && v != nil {
			meta.Set(key, fmt.Sprint(v))
		}
	}
	if meta.Has("tags") {
		meta.Set("tags", metaTags(meta))
	}
	return meta
}

func (p *pushRun) checkRemoteConflict(ctx context.Context) error {
	hasBase := p.saved.hasBase()
	resuming := p.saved.canResume(p.remoteBody, p.curCT, p.baseURL)
	p.remoteUnchanged = hasBase && remoteMatchesBase(p.remoteBody, p.saved.remoteBase(), p.curCT, p.saved.baseContentType(), p.baseURL)

	if p.doc.HasID && !hasBase {
		uploads, err := p.ensureUploads(ctx)
		if err != nil {
			return err
		}
		if p.pm.matchesRemote() && tryAdoptNoBase(p.doc, p.targetCT, p.curCT, p.remoteDoc, p.saved, uploads, p.cfg, p.baseURL, p.opts.WorkDir) != nil {
			p.adopted = true
		} else if !p.opts.Force {
			return errors.New("base unavailable on this machine; run elport pull first. --force overwrites the remote without comparing")
		}
	}
	if p.remote != nil && hasBase && !resuming && !p.remoteUnchanged && !p.opts.Force {
		msg := "remote changed (edited in the Web UI?); run elport pull, then elport merge. --force discards the remote edit"
		if p.opts.DryRun {
			return errors.New(msg)
		}
		uploads, err := p.ensureUploads(ctx)
		if err != nil {
			return err
		}
		return raiseConflict(ctx, p.doc.Path, p.doc.Meta, p.remoteBody, p.curCT, p.saved, uploads, p.remote, p.cfg, msg, p.stderr)
	}
	if p.opts.Force && p.remote != nil && hasBase && !resuming && !p.remoteUnchanged && !p.opts.DryRun && p.stderr != nil {
		_, _ = fmt.Fprintln(p.stderr, "warning: --force is discarding a remote change (the Web-side edit will be lost)")
	}
	if resuming && !p.opts.DryRun && p.remoteBody != "" && p.stderr != nil {
		_, _ = fmt.Fprintln(p.stderr, "warning: resuming an interrupted creation; the remote body is being overwritten")
	}
	return nil
}

func (p *pushRun) confirmPushChanges(ctx context.Context) error {
	if p.modeSwitching {
		detail := fmt.Sprintf("%s → %s", contentTypeName(p.curCT), contentTypeName(p.targetCT))
		question := fmt.Sprintf("switch %s/%d from %s to %s?", p.doc.Entity, p.doc.ID, contentTypeName(p.curCT), contentTypeName(p.targetCT))
		if err := confirmPrompt(ctx, "format switch", detail, question, p.opts); err != nil {
			return err
		}
	}
	if err := confirmPermissionWidening(ctx, p.pm.permChanges, p.opts); err != nil {
		return err
	}
	if p.doc.HasID {
		warnPermissionNarrowing(p.doc.Path, p.pm.permChanges, p.remoteDoc, p.stderr)
	}
	return nil
}

func (p *pushRun) uploadAndResolveURLs(ctx context.Context) (map[string]string, error) {
	rawUploaded := make(map[string]map[string]any, len(p.up.newUploads))
	for _, ap := range p.up.newUploads {
		u, err := p.remote.Upload(ctx, ap)
		if err != nil {
			return nil, err
		}
		rawUploaded[ap.Path()] = u
	}
	uploaded, err := completeUploads(ctx, p.remote, rawUploaded)
	if err != nil {
		return nil, err
	}
	urls := make(map[string]string, len(p.up.approved.Files)+len(p.linkURLs))
	for _, ap := range p.up.approved.Files {
		u, ok := p.up.reused[ap.Path()]
		if !ok {
			u = uploaded[ap.Path()]
		}
		urls[ap.Path()] = transclude.DownloadURL(p.remote.BaseURL, u)
	}
	for k, v := range p.linkURLs {
		urls[k] = v
	}
	return urls, nil
}

func renderOutgoingBody(body LocalBody, approved *plan.Result, urls map[string]string, targetCT int) (string, string, error) {
	outgoing := transclude.ReplaceSpans(string(body), approved.Refs, urls)
	if targetCT != 1 {
		return outgoing, outgoing, nil
	}
	sent, err := render.MarkdownToHTML(outgoing)
	if err != nil {
		return "", "", err
	}
	return outgoing, sent, nil
}

func (p *pushRun) isUnchanged(docLinks map[string]map[string]string, selectedURLs []string, payload map[string]any) bool {
	payloadMatches := p.pm.payloadMatchesRemote(payload)
	if p.adopted && len(p.up.newUploads) == 0 && payloadMatches {
		return true
	}
	attachmentsMatch := p.targetCT != 1 || slices.Equal(selectedURLs, p.saved.AttachmentURLs)
	return p.saved.hasBase() &&
		!p.pendingCreate &&
		p.saved.baseContentType() == p.targetCT &&
		p.curCT == p.targetCT &&
		p.doc.Body == p.saved.localBase() &&
		p.remoteUnchanged &&
		docLinksEqual(docLinks, p.saved.DocLinks) &&
		len(p.up.newUploads) == 0 &&
		attachmentsMatch &&
		len(transclude.UnmatchedDownloadURLs(string(p.remoteBody), p.uploads, p.baseURL)) == 0 &&
		payloadMatches
}

func (p *pushRun) applyRemotePatch(ctx context.Context, payload map[string]any, sent string, unchanged bool) (map[string]any, string, error) {
	stored := p.remoteDoc
	if !unchanged {
		var err error
		stored, err = p.remote.Patch(ctx, payload)
		if err != nil {
			return nil, "", err
		}
	}
	if ct, ok := intField(stored, "content_type"); !ok || ct != p.targetCT {
		if p.targetCT == 1 {
			return nil, "", errors.New("the server did not store this entity in html mode (content_type != 1)")
		}
		return nil, "", errors.New("the server kept this entity out of markdown mode (eLabFTW 5.3.11 to 5.5.2 ignore content_type); upgrade eLabFTW")
	}
	storedBody, hasStoredBody := ExtractPatchBody(stored)
	if !unchanged && !hasStoredBody {
		return nil, "", errors.New("server PATCH response did not include a valid body field")
	}
	if unchanged && !hasStoredBody {
		storedBody = strField(stored, "body")
	}
	if !unchanged && p.targetCT == 1 && p.stderr != nil && !render.EquivHTML(sent, storedBody, p.baseURL) {
		_, _ = fmt.Fprintln(p.stderr, "warning: server modified or stripped unsupported HTML attributes/styles/classes on save; stored body saved as base")
	}
	return stored, storedBody, nil
}

func Push(ctx context.Context, docPath string, api API, cfg *config.Data, opts PushOptions, stdout, stderr io.Writer) (string, error) {
	doc, err := ReadDocument(docPath, cfg)
	if err != nil {
		return "", err
	}
	return PushDocument(ctx, doc, api, cfg, opts, stdout, stderr)
}

func PushDocument(ctx context.Context, doc *Document, api API, cfg *config.Data, opts PushOptions, stdout, stderr io.Writer) (string, error) {
	if err := checkPushLocal(doc, opts.Force); err != nil {
		return "", err
	}
	meta := normalizePushMeta(doc.Meta)
	resolvedProfile, baseURL, _, err := config.BaseTarget(cfg, opts.Profile, metaProfile(meta))
	if err != nil {
		return "", err
	}

	p := &pushRun{
		api:             api,
		doc:             doc,
		meta:            meta,
		metaBase:        syncedMeta(meta),
		remoteDoc:       map[string]any{},
		saved:           &savedState{},
		cfg:             cfg,
		opts:            opts,
		baseURL:         baseURL,
		resolvedProfile: resolvedProfile,
		stdout:          stdout,
		stderr:          stderr,
	}

	if doc.HasID {
		unlockState, err := state.Lock(baseURL, doc.Entity, strconv.Itoa(doc.ID))
		if err != nil {
			return "", err
		}
		defer unlockState()
		if !opts.DryRun && doc.raw != nil {
			if err := verifyDocUnchanged(doc.Path, doc.raw, "push"); err != nil {
				return "", err
			}
		}
		p.remote = &Remote{API: api, Entity: doc.Entity, ID: doc.ID, BaseURL: baseURL}
		p.saved, err = loadState(baseURL, doc.Entity, doc.ID)
		if err != nil {
			return "", err
		}
		if err := checkWorkingCopy(p.saved, doc.Path, doc.Entity, doc.ID); err != nil {
			return "", err
		}
	} else if err := CheckTrackedPath(baseURL, doc.Path, doc.Entity); err != nil {
		return "", err
	}

	if p.remote != nil {
		p.remoteDoc, err = p.remote.Get(ctx)
		if err != nil {
			return "", err
		}
	}
	if truthyField(p.remoteDoc, "locked") {
		return "", fmt.Errorf("%s/%d is locked; unlock it in the Web UI to push (--force does not override a lock)", doc.Entity, doc.ID)
	}

	docFormat := DocFormat(doc.Meta)
	if p.remote != nil {
		p.curCT = remoteContentType(p.remoteDoc)
	}
	p.targetCT, err = resolveEffectiveContentType(docFormat, doc.HasID, true, p.curCT, p.saved, doc.Entity, doc.ID)
	if err != nil {
		return "", err
	}
	localPlan, err := planLocalForCT(string(doc.Body), filepath.Dir(doc.Path), ignoreLayers(cfg), metaAttachments(meta), p.targetCT, stderr)
	if err != nil {
		return "", err
	}
	if err := p.resolveMetadata(ctx); err != nil {
		return "", err
	}

	p.remoteBody = RemoteBody(strField(p.remoteDoc, "body"))
	if err := p.checkRemoteConflict(ctx); err != nil {
		return "", err
	}
	p.modeSwitching = doc.HasID && docFormat != "" && p.targetCT != p.curCT && strings.TrimSpace(string(p.remoteBody)) != ""
	if !opts.DryRun {
		if err := p.confirmPushChanges(ctx); err != nil {
			return "", err
		}
	}

	p.up, err = approveLocalUploads(localPlan, filepath.Dir(doc.Path), p.remote != nil, p.remoteDoc, p.saved, p.remoteBody, p.curCT, baseURL, stderr)
	if err != nil {
		return "", err
	}
	p.linkURLs, p.linkTargets, err = resolveDocumentLinks(p.up.approved.Refs, opts.WorkDir, stderr)
	if err != nil {
		return "", err
	}
	if p.remote != nil && (len(p.up.approved.Files) > 0 || strings.Contains(string(p.remoteBody), "app/download.php?")) {
		if _, err := p.ensureUploads(ctx); err != nil {
			return "", err
		}
	}
	p.up.matchUploads(p.uploads)

	if opts.DryRun {
		p.writeDryRun(ctx)
		return "dry run", nil
	}
	if err := confirmLargeUploads(ctx, p.up.newUploads, opts); err != nil {
		return "", err
	}

	p.pendingCreate = p.saved.PendingCreate
	p.isNew = !doc.HasID
	if p.isNew {
		unlockNew, err := p.createRemoteEntity(ctx)
		if err != nil {
			return "", err
		}
		defer unlockNew()
		p.pendingCreate = true
	}

	p.initialCT = p.curCT
	if p.isNew {
		p.initialCT = p.targetCT
	}
	narrowedEarly := false
	if narrowing := p.pm.narrowingPayload(); len(narrowing) > 0 && len(p.up.newUploads) > 0 {
		if err := p.checkPreWrite(ctx, nil, false); err != nil {
			return "", err
		}
		if _, err := p.remote.Patch(ctx, narrowing); err != nil {
			return "", err
		}
		narrowedEarly = true
	}

	urls, err := p.uploadAndResolveURLs(ctx)
	if err != nil {
		return "", err
	}
	docLinks := writtenLinks(p.up.approved.Refs, string(doc.Body), urls)
	outgoing, sent, err := renderOutgoingBody(doc.Body, p.up.approved, urls, p.targetCT)
	if err != nil {
		return "", err
	}

	payload := p.pm.patchPayload(sent, p.targetCT)
	selectedURLs := selectedAttachmentURLs(p.up.approved, urls)
	unchanged := p.isUnchanged(docLinks, selectedURLs, payload)
	remembered := rememberRemotePathsForSources(p.saved, baseURL, p.up.extraRemotePaths, p.up.remoteSources...)
	if !unchanged {
		if err := p.checkPreWrite(ctx, p.up.newUploads, narrowedEarly); err != nil {
			return "", err
		}
		if p.pendingCreate {
			if err := saveState(baseURL, doc.Entity, doc.ID, doc.Path, p.saved.provisionalState(sent, p.targetCT, remembered)); err != nil {
				return "", err
			}
		}
	}

	dateValue := ""
	if !unchanged {
		dateValue, _ = p.pm.dateDiffers(!p.isNew)
	}
	stored, storedBody, err := p.applyRemotePatch(ctx, payload, sent, unchanged)
	if err != nil {
		return "", err
	}

	record := syncedState(RemoteBody(storedBody), doc.Body, outgoing, p.metaBase, p.targetCT, docLinks, p.saved.Links, selectedURLs, remembered)
	if err := saveState(baseURL, doc.Entity, doc.ID, doc.Path, record); err != nil {
		return "", err
	}
	if !unchanged && p.targetCT != 1 {
		WarnRawHTMLOnV6(ctx, api, string(doc.Body), stderr)
	}

	for _, tag := range newMetaTags(p.meta, p.remoteDoc) {
		if err := api.AddTag(ctx, doc.Entity, doc.ID, tag); err != nil {
			return "", err
		}
	}
	newLinks, err := p.syncEntityLinks(ctx, record)
	if err != nil {
		return "", err
	}

	return p.writeReport(pushReport{
		newLinks:  newLinks,
		dateValue: dateValue,
		shareURL:  strField(stored, "sharelink"),
	}), nil
}
