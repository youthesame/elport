package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/transclude"
)

func joinBaseNames(paths []string) string {
	if len(paths) == 0 {
		return "none"
	}
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return strings.Join(names, ", ")
}

func Status(ctx context.Context, docPath string, api API, cfg *config.Data, profile string, stdout, stderr io.Writer) (string, error) {
	doc, err := ReadDocument(docPath, cfg)
	if err != nil {
		return "", err
	}
	return StatusDocument(ctx, doc, api, cfg, profile, stdout, stderr)
}

func planLocalForCT(body, docDir string, ignore []transclude.IgnoreLayer, attachments []string, ct int, stderr io.Writer) (*plan.LocalResult, error) {
	if ct == 1 {
		return plan.LocalCandidatesHTML(body, docDir, ignore, attachments, stderr)
	}
	return plan.LocalCandidates(body, docDir, ignore, attachments, stderr)
}

type uploadPlan struct {
	approved         *plan.Result
	remoteSources    []plan.RemoteSource
	extraRemotePaths []string
	reused           map[string]transclude.Upload
	newUploads       []plan.ApprovedUploadPath
}

func approveLocalUploads(
	localPlan *plan.LocalResult,
	docDir string,
	hasRemote bool,
	remoteDoc map[string]any,
	saved map[string]any,
	remoteBody RemoteBody,
	curCT int,
	baseURL string,
	warn io.Writer,
) (*uploadPlan, error) {
	remoteSources := remoteSourcesForPlan(remoteDoc, saved, remoteBody)
	var extraRemotePaths []string
	if hasRemote {
		extraRemotePaths = extractRemotePathsForBody(string(remoteBody), curCT, baseURL)
	}
	allRemotePaths := mergeUniqueStrings(savedStringList(saved, "remote_paths"), extraRemotePaths)
	approved, err := plan.ApproveFromLocalSources(localPlan, docDir, remoteSources, allRemotePaths, warn)
	if err != nil {
		return nil, err
	}
	return &uploadPlan{
		approved:         approved,
		remoteSources:    remoteSources,
		extraRemotePaths: extraRemotePaths,
		reused:           map[string]transclude.Upload{},
	}, nil
}

func (u *uploadPlan) matchUploads(uploads []transclude.Upload) {
	u.reused = map[string]transclude.Upload{}
	u.newUploads = nil
	if u.approved == nil || len(u.approved.Files) == 0 {
		return
	}
	index := IndexUploads(uploads)
	for _, ap := range u.approved.Files {
		if matched, ok := index.Match(ap.Path()); ok {
			u.reused[ap.Path()] = matched
		} else {
			u.newUploads = append(u.newUploads, ap)
		}
	}
}

func statusMetaDiffs(doc *Document, saved, remoteDoc map[string]any, online, hasBase bool) []string {
	if !online && !hasBase {
		return nil
	}
	var rm map[string]any
	if online {
		rm = remoteMeta(remoteDoc)
	}
	return diffMetaKeys(EditedMeta(doc.Meta, saved), nil, remoteDoc, rm, online)
}

func StatusDocument(ctx context.Context, doc *Document, api API, cfg *config.Data, profile string, stdout, stderr io.Writer) (string, error) {
	docPath := doc.Path
	var err error
	var saved map[string]any
	var remote *Remote
	var baseURL string
	if doc.HasID {
		_, baseURL, _, err = config.BaseTarget(cfg, profile, metaProfile(doc.Meta))
		if err != nil {
			return "", err
		}
		remote = &Remote{API: api, Entity: doc.Entity, ID: doc.ID, BaseURL: baseURL}
		saved, err = state.Load(baseURL, doc.Entity, strconv.Itoa(doc.ID))
		if err != nil {
			return "", err
		}
		if err := CheckWorkingCopy(saved, docPath, doc.Entity, doc.ID); err != nil {
			return "", err
		}
	}

	ignore := ignoreLayers(cfg)
	docFormat := DocFormat(doc.Meta)
	hasBase := HasBase(saved)

	var remoteDoc map[string]any
	var uploads []transclude.Upload
	var remoteErr error
	if remote != nil {
		remoteDoc, remoteErr = remote.Get(ctx)
		if remoteErr == nil {
			uploads, remoteErr = remote.Uploads(ctx, remoteDoc)
		}
	}

	online := remote != nil && remoteErr == nil
	curCT := 0
	if online {
		curCT = remoteContentType(remoteDoc)
	}
	targetCT, modeErr := ResolveEffectiveContentType(docFormat, doc.HasID, online, curCT, saved, doc.Entity, doc.ID)
	modeMismatch := modeErr != nil
	if modeMismatch {
		targetCT = curCT
	}

	localPlan, err := planLocalForCT(string(doc.Body), filepath.Dir(docPath), ignore, metaAttachments(doc.Meta), targetCT, stderr)
	if err != nil {
		return "", err
	}

	var summary []string
	if online && !modeMismatch && docFormat != "" && targetCT != curCT {
		_, _ = fmt.Fprintf(stdout, "format: %s → %s\n", contentTypeName(curCT), contentTypeName(targetCT))
		summary = append(summary, "format switch")
	} else if docFormat != "" {
		_, _ = fmt.Fprintf(stdout, "format: %s\n", docFormat)
	}
	if !hasBase {
		_, _ = fmt.Fprintln(stdout, "local: base unavailable (comparison unavailable)")
		summary = append(summary, "no base")
	} else if doc.Body == LocalBody(strField(saved, "local_base")) {
		_, _ = fmt.Fprintln(stdout, "local: clean")
	} else {
		_, _ = fmt.Fprintln(stdout, `local: dirty (use "elport push")`)
		summary = append(summary, "local dirty")
	}
	localFiles := localPlan.LocalFiles()
	_, _ = fmt.Fprintf(stdout, "uploads local: %s\n", joinBaseNames(localFiles))

	if remote == nil {
		_, _ = fmt.Fprintf(stdout, "uploads new: %s\n", joinBaseNames(localFiles))
		_, _ = fmt.Fprintln(stdout, "uploads reuse: none")
		_, _ = fmt.Fprintln(stdout, "remote: no id (comparison unavailable)")
		return "not pushed yet", nil
	}

	if remoteErr != nil {
		var notFound client.NotFoundError
		if errors.As(remoteErr, &notFound) {
			_, _ = fmt.Fprintln(stdout, "remote: missing (deleted on the server?)")
			return "remote missing", nil
		}
		var connErr client.ConnectionError
		if errors.As(remoteErr, &connErr) {
			_, _ = fmt.Fprintln(stdout, "uploads reuse: unavailable (offline?)")
			_, _ = fmt.Fprintln(stdout, "remote: unavailable (offline?)")
			_, _ = fmt.Fprintln(stdout, "mode: unavailable (offline?)")
			if metaDiffs := statusMetaDiffs(doc, saved, nil, false, hasBase); len(metaDiffs) > 0 {
				_, _ = fmt.Fprintf(stdout, "metadata: %s\n", strings.Join(metaDiffs, ", "))
			}
			return "remote unavailable (offline?)", nil
		}
		return "", remoteErr
	}

	WarnUnmatchedAttachments(string(doc.Body), uploads, remote.BaseURL, stderr)
	if targetCT != 1 {
		WarnRawHTMLOnV6(ctx, api, string(doc.Body), stderr)
	}

	remoteBody := RemoteBody(strField(remoteDoc, "body"))
	up, err := approveLocalUploads(localPlan, filepath.Dir(docPath), true, remoteDoc, saved, remoteBody, curCT, baseURL, stderr)
	if err != nil {
		return "", err
	}
	up.matchUploads(uploads)

	var reusedNames, newNames []string
	for _, ap := range up.approved.Files {
		name := filepath.Base(ap.Path())
		if _, matched := up.reused[ap.Path()]; matched {
			reusedNames = append(reusedNames, name)
		} else {
			newNames = append(newNames, name)
		}
	}
	if len(newNames) == 0 {
		_, _ = fmt.Fprintln(stdout, "uploads new: none")
	} else {
		_, _ = fmt.Fprintf(stdout, "uploads new: %s\n", strings.Join(newNames, ", "))
		summary = append(summary, fmt.Sprintf("%d new upload(s)", len(newNames)))
	}
	if len(reusedNames) == 0 {
		_, _ = fmt.Fprintln(stdout, "uploads reuse: none")
	} else {
		_, _ = fmt.Fprintf(stdout, "uploads reuse: %s\n", strings.Join(reusedNames, ", "))
	}

	mode := "unknown"
	if ct, ok := intField(remoteDoc, "content_type"); ok {
		switch ct {
		case 1:
			mode = "html"
		case 2:
			mode = "markdown"
		default:
			mode = strconv.Itoa(ct)
		}
	}
	_, _ = fmt.Fprintf(stdout, "mode: %s\n", mode)

	locked := truthyField(remoteDoc, "locked")
	if locked {
		_, _ = fmt.Fprintln(stdout, "lock: locked (push refused; unlock in the Web UI)")
	}

	permChanges := PermissionChanges(EditedMeta(doc.Meta, saved), remoteDoc, nil, true)
	if len(permChanges) > 0 {
		permKeywords := map[int]string{}
		for kw, lvl := range frontmatter.PermissionLevels {
			permKeywords[lvl] = kw
		}
		parts := make([]string, 0, len(permChanges))
		differs := false
		for _, ch := range permChanges {
			if ch.Target == ch.Current {
				parts = append(parts, fmt.Sprintf("%s unchanged", ch.Field))
			} else {
				curName := permKeywords[ch.Current]
				if curName == "" {
					curName = strconv.Itoa(ch.Current)
				}
				parts = append(parts, fmt.Sprintf("%s %s→%s", ch.Field, curName, ch.Keyword))
				differs = true
			}
		}
		_, _ = fmt.Fprintf(stdout, "permissions: %s\n", strings.Join(parts, ", "))
		if differs {
			summary = append(summary, "permissions differ")
		}
	}

	if metaDiffs := statusMetaDiffs(doc, saved, remoteDoc, true, hasBase); len(metaDiffs) > 0 {
		_, _ = fmt.Fprintf(stdout, "metadata: %s\n", strings.Join(metaDiffs, ", "))
		summary = append(summary, "metadata differs")
	}

	if newTags := newMetaTags(doc.Meta, remoteDoc); len(newTags) > 0 {
		_, _ = fmt.Fprintf(stdout, "tags +: %s\n", strings.Join(newTags, ", "))
		summary = append(summary, fmt.Sprintf("%d new tag(s)", len(newTags)))
	}

	if !hasBase {
		_, _ = fmt.Fprintln(stdout, "remote: base unavailable (comparison unavailable)")
	} else if remoteMatchesBase(remoteBody, RemoteBody(strField(saved, "remote_base")), curCT, savedBaseContentType(saved), baseURL) {
		_, _ = fmt.Fprintln(stdout, "remote: unchanged")
	} else {
		_, _ = fmt.Fprintln(stdout, `remote: changed (use "elport pull")`)
		summary = append(summary, "remote changed")
	}
	if modeMismatch {
		_, _ = fmt.Fprintf(stdout, "mode mismatch: local base is %s, remote is %s\n", contentTypeName(SavedContentType(saved)), contentTypeName(curCT))
		summary = append(summary, "mode mismatch")
	}
	if locked {
		summary = append(summary, "locked")
	}
	if len(summary) == 0 {
		return UpToDate, nil
	}
	return strings.Join(summary, ", "), nil
}

func normalizeRemoteDiff(text string) string {
	s := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.TrimRight(s, "\n") + "\n"
}

func splitLinesKeepEnds(s string) []string {
	if s == "" {
		return nil
	}
	var lines []string
	start := 0
	for i := range len(s) {
		if s[i] == '\n' {
			lines = append(lines, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func Diff(ctx context.Context, docPath string, api API, cfg *config.Data, profile string, baseOnly bool, stdout, stderr io.Writer) error {
	doc, err := ReadDocument(docPath, cfg)
	if err != nil {
		return err
	}
	return DiffDocument(ctx, doc, api, cfg, profile, baseOnly, stdout, stderr)
}

func DiffDocument(ctx context.Context, doc *Document, api API, cfg *config.Data, profile string, baseOnly bool, stdout, stderr io.Writer) error {
	docPath := doc.Path
	var saved map[string]any
	var remote *Remote
	if doc.HasID {
		_, baseURL, _, err := config.BaseTarget(cfg, profile, metaProfile(doc.Meta))
		if err != nil {
			return err
		}
		remote = &Remote{API: api, Entity: doc.Entity, ID: doc.ID, BaseURL: baseURL}
		saved, err = state.Load(baseURL, doc.Entity, strconv.Itoa(doc.ID))
		if err != nil {
			return err
		}
	}

	var other, local, fromFile string
	if baseOnly {
		if !HasBase(saved) {
			return errors.New("base unavailable; cannot show --base diff")
		}
		other = strField(saved, "local_base")
		local = string(doc.Body)
		fromFile = "base"
	} else {
		if remote == nil {
			return errors.New("id is required")
		}
		remoteDoc, err := remote.Get(ctx)
		if err != nil {
			return err
		}
		uploads, err := remote.Uploads(ctx, remoteDoc)
		if err != nil {
			return err
		}
		curCT := remoteContentType(remoteDoc)
		rawRemote := RemoteBody(strField(remoteDoc, "body"))
		lifted, err := liftRemoteForSync(rawRemote, curCT, saved, uploads, filepath.Dir(docPath), remote.BaseURL, HasBase(saved) && savedBaseContentType(saved) == curCT, cfg, metaAttachments(doc.Meta))
		if err != nil {
			return err
		}
		other = normalizeRemoteDiff(lifted.source)
		local = normalizeRemoteDiff(string(doc.Body))
		fromFile = "remote"
	}

	ud := difflib.UnifiedDiff{
		A:        splitLinesKeepEnds(other),
		B:        splitLinesKeepEnds(local),
		FromFile: fromFile,
		ToFile:   "local",
		Context:  3,
	}
	diffText, err := difflib.GetUnifiedDiffString(ud)
	if err != nil {
		return err
	}
	if !baseOnly && diffText != "" && stderr != nil {
		_, _ = fmt.Fprintln(stderr, "note: server normalization noise may remain in this diff")
	}
	_, err = io.WriteString(stdout, diffText)
	return err
}
