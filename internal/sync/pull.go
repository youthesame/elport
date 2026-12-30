package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/transclude"
)

func verifyDocUnchanged(docPath string, initial []byte, cmd string) error {
	current, err := os.ReadFile(docPath)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, initial) {
		return fmt.Errorf("local document changed during %s; re-run 'elport %s'", cmd, cmd)
	}
	return nil
}

func Pull(ctx context.Context, docPath string, api API, cfg *config.Data, profile string, stdout, stderr io.Writer) (string, error) {
	doc, err := ReadDocument(docPath, cfg)
	if err != nil {
		return "", err
	}
	return PullDocument(ctx, doc, api, cfg, profile, stdout, stderr)
}

func PullDocument(ctx context.Context, doc *Document, api API, cfg *config.Data, profile string, stdout, stderr io.Writer) (string, error) {
	docPath, initialRaw := doc.Path, doc.raw
	if initialRaw == nil {
		return "", errors.New("document was not read from disk; re-run 'elport pull'")
	}
	if !doc.HasID {
		return "", errors.New("id is required")
	}
	_, baseURL, _, err := config.BaseTarget(cfg, profile, metaProfile(doc.Meta))
	if err != nil {
		return "", err
	}
	remote := &Remote{API: api, Entity: doc.Entity, ID: doc.ID, BaseURL: baseURL}
	unlockState, err := state.Lock(baseURL, doc.Entity, strconv.Itoa(doc.ID))
	if err != nil {
		return "", err
	}
	defer unlockState()
	saved, err := loadState(baseURL, doc.Entity, doc.ID)
	if err != nil {
		return "", err
	}
	if err := checkWorkingCopy(saved, docPath, doc.Entity, doc.ID); err != nil {
		return "", err
	}
	remoteDoc, err := remote.Get(ctx)
	if err != nil {
		return "", err
	}
	curCT := remoteContentType(remoteDoc)
	targetCT, err := resolveEffectiveContentType(DocFormat(doc.Meta), true, true, curCT, saved, doc.Entity, doc.ID)
	if err != nil {
		return "", err
	}
	hasBase := saved.hasBase()
	if hasBase {
		savedCT := saved.baseContentType()
		if savedCT != curCT {
			return "", fmt.Errorf("%s/%d mode mismatch (local base is %s, remote is %s); inspect with 'elport diff' or run 'elport push' to apply 'format: %s'", doc.Entity, doc.ID, contentTypeName(savedCT), contentTypeName(curCT), DocFormat(doc.Meta))
		}
	}

	remoteBody := RemoteBody(strField(remoteDoc, "body"))
	upToDate := hasBase && remoteMatchesBase(remoteBody, saved.remoteBase(), curCT, saved.baseContentType(), baseURL)
	baseMeta := saved.MetaBase
	localDirty := hasBase && doc.Body != saved.localBase()
	uploads, err := remote.Uploads(ctx, remoteDoc)
	if err != nil {
		return "", err
	}
	nameWhatIsAside(remote, remoteDoc, uploads, stderr)

	if localDirty && upToDate {
		merged, newBase := mergeMeta(doc.Meta, baseMeta, remoteDoc)
		_, _ = fmt.Fprintln(stdout, "remote: unchanged (local differs from the last sync; nothing to pull)")
		if metaEqual(merged, doc.Meta) && mapEqual(newBase, baseMeta) {
			return UpToDate, nil
		}
		if err := verifyDocUnchanged(docPath, initialRaw, "pull"); err != nil {
			return "", err
		}
		if !metaEqual(merged, doc.Meta) {
			if err := AtomicWriteDoc(docPath, frontmatter.Render(merged, string(doc.Body))); err != nil {
				return "", err
			}
			_, _ = fmt.Fprintf(stdout, "  metadata updated in %s\n", filepath.Base(docPath))
		}
		if err := saveState(baseURL, doc.Entity, doc.ID, "", saved.withMetaBase(newBase)); err != nil {
			return "", err
		}
		return UpToDate, nil
	}

	for _, u := range uploads {
		if IsHiddenUpload(u) && stderr != nil {
			_, _ = fmt.Fprintf(stderr, "warning: refusing to place hidden file attachment: %s\n", transclude.UploadName(u))
		}
	}

	docDir := filepath.Dir(docPath)

	if !hasBase && strings.TrimSpace(string(doc.Body)) != "" {
		if adopted := tryAdoptNoBase(doc, targetCT, curCT, remoteDoc, saved, uploads, cfg, baseURL, ""); adopted != nil {
			mergedMeta, newBase := mergeMeta(doc.Meta, baseMeta, remoteDoc)
			if err := verifyDocUnchanged(docPath, initialRaw, "pull"); err != nil {
				return "", err
			}
			if !metaEqual(mergedMeta, doc.Meta) {
				if err := AtomicWriteDoc(docPath, frontmatter.Render(mergedMeta, doc.rawBody)); err != nil {
					return "", err
				}
			}
			remembered := rememberRemotePathsForSources(saved, baseURL, extractRemotePathsForBody(string(remoteBody), curCT, baseURL))
			record := syncedState(remoteBody, doc.Body, adopted.outgoingBase, newBase, curCT, adopted.docLinks, nil, adopted.attachmentURLs, remembered)
			if err := saveState(baseURL, doc.Entity, doc.ID, docPath, record); err != nil {
				return "", err
			}
			_, _ = fmt.Fprintf(stdout, "adopted %s/%d: up to date\n", doc.Entity, doc.ID)
			return UpToDate, nil
		}
	}

	if localDirty {
		return "", raiseConflict(
			ctx,
			docPath,
			doc.Meta,
			remoteBody,
			curCT,
			saved,
			uploads,
			remote,
			cfg,
			fmt.Sprintf("local changes conflict; merge %s", filepath.Base(SidecarPath(docPath))),
			stderr,
		)
	}

	lifted, err := liftRemoteForSync(remoteBody, curCT, saved, uploads, docDir, baseURL, hasBase && saved.baseContentType() == curCT, cfg, metaAttachments(doc.Meta))
	if err != nil {
		return "", err
	}
	if lifted.lossyConflict {
		return "", raiseConflict(
			ctx,
			docPath,
			doc.Meta,
			remoteBody,
			curCT,
			saved,
			uploads,
			remote,
			cfg,
			fmt.Sprintf("remote edit touches local-only comments or markup; merge %s", filepath.Base(SidecarPath(docPath))),
			stderr,
		)
	}

	source := LocalBody(lifted.source)
	used := lifted.used

	sidecar := SidecarPath(docPath)
	if err := rejectSidecarAttachmentCollisions(used, docPath, sidecar, BaseSidecarPath(docPath)); err != nil {
		return "", err
	}
	suffixed := make([]suffixedUpload, len(used))
	for i, u := range used {
		suffixed[i] = suffixedUpload{upload: u, suffix: ".remote"}
	}
	if err := rejectAttachmentConflictNameCollisions(used, suffixed); err != nil {
		return "", err
	}

	noBaseConflict := !hasBase && strings.TrimSpace(string(doc.Body)) != "" && doc.Body != source
	if noBaseConflict {
		if err := rejectExistingSidecars(docDir, []sidecarWrite{{name: filepath.Base(sidecar), content: lifted.fullSource}}); err != nil {
			return "", err
		}
		attConflicts, err := PlaceAttachments(ctx, docDir, remote, used, ".remote", stderr)
		if err != nil {
			return "", err
		}
		if err := AtomicWriteDoc(sidecar, lifted.fullSource); err != nil {
			return "", err
		}
		msg := fmt.Sprintf("base unavailable; remote written to %s", filepath.Base(sidecar))
		if len(attConflicts) > 0 {
			msg += "; attachment conflicts written to: " + strings.Join(attConflicts, ", ")
		}
		return "", errors.New(msg)
	}

	names := sortedUploadNames(used)
	var newFiles []string
	regularExisting := make(map[string]bool, len(names))
	for _, n := range names {
		info, err := os.Lstat(filepath.Join(docDir, n))
		if errors.Is(err, os.ErrNotExist) {
			newFiles = append(newFiles, n)
		} else if err != nil {
			return "", err
		} else if info.Mode().IsRegular() {
			regularExisting[n] = true
		}
	}

	toPlace := used
	if hasBase && upToDate && doc.Body == source {
		toPlace = make([]transclude.Upload, 0, len(used))
		for _, u := range used {
			if !regularExisting[transclude.UploadName(u)] {
				toPlace = append(toPlace, u)
			}
		}
	}

	attConflicts, err := PlaceAttachments(ctx, docDir, remote, toPlace, ".remote", stderr)
	if err != nil {
		return "", err
	}
	if len(attConflicts) > 0 {
		return "", fmt.Errorf(
			"attachment conflicts written to: %s; the server holds other versions: replace each file with its .remote copy, then run 'elport pull' again",
			strings.Join(attConflicts, ", "),
		)
	}

	mergedMeta, newBase := mergeMeta(doc.Meta, baseMeta, remoteDoc)
	docChanged := !upToDate || !metaEqual(mergedMeta, doc.Meta) || doc.Body != source
	if err := verifyDocUnchanged(docPath, initialRaw, "pull"); err != nil {
		return "", err
	}
	if docChanged {
		if err := AtomicWriteDoc(docPath, frontmatter.Render(mergedMeta, string(source))); err != nil {
			return "", err
		}
	}

	var attURLs []string
	if curCT == 1 {
		attURLs = attachmentURLsFromRemoteBody(string(remoteBody), uploads, baseURL)
	}
	remembered := rememberRemotePathsForSources(
		saved,
		baseURL,
		lifted.remotePaths,
		plan.RemoteSource{Body: string(saved.remoteBase()), ContentType: saved.baseContentType()},
		plan.RemoteSource{Body: string(saved.pendingRemote()), ContentType: saved.pendingRemoteContentType()},
	)
	record := syncedState(remoteBody, source, lifted.outgoing, newBase, curCT, lifted.validDocLinks, saved.Links, attURLs, remembered)
	if err := saveState(baseURL, doc.Entity, doc.ID, docPath, record); err != nil {
		return "", err
	}

	title := strField(mergedMeta.Values, "title")
	if title == "" {
		title = strField(remoteDoc, "title")
	}
	if title == "" {
		title = PathStem(filepath.Base(docPath))
	}
	_, _ = fmt.Fprintf(stdout, "pulled %s/%d: %s\n", doc.Entity, doc.ID, title)
	var wrote []string
	if docChanged {
		wrote = append(wrote, filepath.Base(docPath))
	}
	wrote = append(wrote, newFiles...)
	if len(wrote) > 0 {
		_, _ = fmt.Fprintf(stdout, "  wrote %s\n", strings.Join(wrote, ", "))
	} else {
		_, _ = fmt.Fprintln(stdout, "  up to date")
	}
	if shareURL := strField(remoteDoc, "sharelink"); shareURL != "" {
		_, _ = fmt.Fprintf(stdout, "  → %s\n", shareURL)
	}
	if len(newFiles) > 0 {
		return fmt.Sprintf("pulled (%d new attachment(s))", len(newFiles)), nil
	}
	if upToDate {
		return UpToDate, nil
	}
	return "pulled", nil
}
