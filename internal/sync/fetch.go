package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/fsx"
	"github.com/youthesame/elport/internal/transclude"
)

func PathStem(base string) string {
	idx := strings.LastIndexByte(base, '.')
	if idx <= 0 || idx == len(base)-1 {
		return base
	}
	allDots := true
	for i := range idx {
		if base[i] != '.' {
			allDots = false
			break
		}
	}
	if allDots {
		return base
	}
	return base[:idx]
}

func SidecarPath(docPath string) string {
	return filepath.Join(filepath.Dir(docPath), PathStem(filepath.Base(docPath))+".remote.md")
}

func BaseSidecarPath(docPath string) string {
	return filepath.Join(filepath.Dir(docPath), PathStem(filepath.Base(docPath))+".base.md")
}

func AtomicWriteDoc(docPath, content string) error {
	root, err := fsx.OpenRoot(filepath.Dir(docPath))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.AtomicWrite(filepath.Base(docPath), []byte(content), 0o600)
}

func WriteNewDocNoClobber(docPath, content string) error {
	root, err := fsx.OpenRoot(filepath.Dir(docPath))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.WriteNewNoClobber(filepath.Base(docPath), []byte(content), 0o600)
}

func rejectSidecarAttachmentCollisions(uploads []transclude.Upload, docPath string, sidecars ...string) error {
	docName := transclude.Fold(filepath.Base(docPath))
	names := make(map[string]bool, len(sidecars))
	for _, s := range sidecars {
		names[transclude.Fold(filepath.Base(s))] = true
	}
	for _, u := range uploads {
		name := transclude.UploadName(u)
		folded := transclude.Fold(name)
		if folded == docName {
			return fmt.Errorf("document filename conflicts with attachment: %s", name)
		}
		if names[folded] {
			return fmt.Errorf("sidecar conflicts with attachment: %s", name)
		}
	}
	return nil
}

type suffixedUpload struct {
	upload transclude.Upload
	suffix string
}

func rejectAttachmentConflictNameCollisions(planned []transclude.Upload, suffixed []suffixedUpload) error {
	plannedNames := make(map[string]bool, len(planned))
	for _, u := range planned {
		plannedNames[transclude.Fold(transclude.UploadName(u))] = true
	}
	for _, item := range suffixed {
		conflictName := transclude.UploadName(item.upload) + item.suffix
		if plannedNames[transclude.Fold(conflictName)] {
			return fmt.Errorf("attachment %s conflict-name collision", conflictName)
		}
	}
	return nil
}

func hasElportFrontmatter(data []byte) bool {
	if !frontmatter.HasOpener(data) || !utf8.Valid(data) {
		return false
	}
	_, ok := frontmatter.TextMeta(string(data))
	return ok
}

func placeConflictAttachment(root *fsx.RootDir, name string, data []byte) error {
	err := root.WriteNewNoClobber(name, data, 0o600)
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, readErr := root.ReadFile(name)
	if readErr != nil {
		return readErr
	}
	if !bytes.Equal(existing, data) {
		return fmt.Errorf("refusing to overwrite existing file at attachment conflict path: %s", name)
	}
	return nil
}

func PlaceAttachments(ctx context.Context, docDir string, remote *Remote, uploads []transclude.Upload, conflictSuffix string, stderr io.Writer) ([]string, error) {
	if conflictSuffix == "" {
		conflictSuffix = ".remote"
	}
	root, err := fsx.OpenRoot(docDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	var conflicts []string
	for _, upload := range uploads {
		name := transclude.UploadName(upload)
		if IsHiddenUpload(upload) {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "warning: refusing to place hidden file attachment: %s\n", name)
			}
			continue
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			return nil, fmt.Errorf("unsafe attachment destination: %s", name)
		}
		if info, err := root.Lstat(name); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("unsafe attachment destination: %s", name)
			}
			digest := RemoteSHA256(upload)
			if digest != "" && info.Mode().IsRegular() {
				if localDigest, derr := SHA256File(filepath.Join(docDir, name)); derr == nil && localDigest == digest {
					continue
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}

		data, err := DownloadVerified(ctx, remote, upload)
		if err != nil {
			return nil, err
		}
		if hasElportFrontmatter(data) {
			return nil, fmt.Errorf("refusing to place attachment with elport front matter: %s", name)
		}

		err = root.WriteNewNoClobber(name, data, 0o666)
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		existing, readErr := root.ReadFile(name)
		if readErr != nil {
			return nil, readErr
		}
		if !bytes.Equal(existing, data) {
			conflictName := name + conflictSuffix
			if cerr := placeConflictAttachment(root, conflictName, data); cerr != nil {
				return nil, cerr
			}
			conflicts = append(conflicts, conflictName)
		}
	}
	return conflicts, nil
}

func Fetch(ctx context.Context, docPath string, api API, cfg *config.Data, profile string, stdout, stderr io.Writer) (string, error) {
	doc, err := ReadDocument(docPath, cfg)
	if err != nil {
		return "", err
	}
	return FetchDocument(ctx, doc, api, cfg, profile, stdout, stderr)
}

func FetchDocument(ctx context.Context, doc *Document, api API, cfg *config.Data, profile string, stdout, stderr io.Writer) (string, error) {
	docPath := doc.Path
	if !doc.HasID {
		return "", errors.New("id is required")
	}
	_, baseURL, _, err := config.BaseTarget(cfg, profile, metaProfile(doc.Meta))
	if err != nil {
		return "", err
	}
	remote := &Remote{API: api, Entity: doc.Entity, ID: doc.ID, BaseURL: baseURL}
	uploads, err := remote.Uploads(ctx, nil)
	if err != nil {
		return "", err
	}
	for _, u := range uploads {
		if IsHiddenUpload(u) && stderr != nil {
			_, _ = fmt.Fprintf(stderr, "warning: refusing to place hidden file attachment: %s\n", transclude.UploadName(u))
		}
	}
	attachments := ReversibleUploads(uploads)
	if err := rejectSidecarAttachmentCollisions(attachments, docPath, SidecarPath(docPath), BaseSidecarPath(docPath)); err != nil {
		return "", err
	}
	suffixed := make([]suffixedUpload, len(attachments))
	for i, u := range attachments {
		suffixed[i] = suffixedUpload{upload: u, suffix: ".remote"}
	}
	if err := rejectAttachmentConflictNameCollisions(attachments, suffixed); err != nil {
		return "", err
	}
	conflicts, err := PlaceAttachments(ctx, filepath.Dir(docPath), remote, attachments, ".remote", stderr)
	if err != nil {
		return "", err
	}
	nameSet := map[string]bool{}
	for _, u := range attachments {
		nameSet[transclude.UploadName(u)] = true
	}
	names := make([]string, 0, len(nameSet))
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)
	_, _ = fmt.Fprintf(stdout, "fetched %s/%d: %d attachment(s)\n", doc.Entity, doc.ID, len(names))
	if len(names) > 0 {
		_, _ = fmt.Fprintf(stdout, "  %s\n", strings.Join(names, ", "))
	}
	if len(conflicts) > 0 {
		_, _ = fmt.Fprintf(stdout, "  conflicts written to: %s\n", strings.Join(conflicts, ", "))
		return fmt.Sprintf("fetched %d attachment(s); conflicts: %s", len(names), strings.Join(conflicts, ", ")), nil
	}
	return fmt.Sprintf("fetched %d attachment(s)", len(names)), nil
}

func nameWhatIsAside(remote *Remote, remoteDoc map[string]any, uploads []transclude.Upload, stderr io.Writer) {
	if stderr == nil {
		return
	}
	body := strField(remoteDoc, "body")
	nameSet := map[string]bool{}
	for _, u := range uploads {
		stored := u.LongName
		if idx := strings.LastIndexByte(stored, '/'); idx >= 0 {
			stored = stored[idx+1:]
		}
		if !strings.Contains(body, stored) {
			nameSet[transclude.UploadName(u)] = true
		}
	}
	names := make([]string, 0, len(nameSet))
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)
	var parts []string
	if len(names) > 0 {
		parts = append(parts, fmt.Sprintf("%d attachment(s) (%s)", len(names), strings.Join(names, ", ")))
	}
	for _, item := range []struct {
		key  string
		word string
	}{
		{"compounds_links", "compound"},
		{"steps", "step"},
		{"comments", "comment"},
	} {
		if list, ok := remoteDoc[item.key].([]any); ok && len(list) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s(s)", len(list), item.word))
		}
	}
	if len(parts) > 0 {
		_, _ = fmt.Fprintf(stderr, "not shown in the body: %s; see %s\n", strings.Join(parts, ", "), EntityURL(remote.BaseURL, remote.Entity, remote.ID))
	}
}

func readable(ctx context.Context, remote *Remote, remoteDoc map[string]any, stderr io.Writer) (*ReadableEntity, error) {
	r, err := Inspect(ctx, remote, remoteDoc)
	if err != nil {
		return nil, err
	}
	if stderr == nil {
		return r, nil
	}
	nameWhatIsAside(remote, remoteDoc, r.uploads, stderr)
	for _, link := range r.Links {
		_, _ = fmt.Fprintf(stderr, "%s %s/%s: %s\n", link.Direction, link.Entity, link.ID, link.Title)
	}
	for _, s := range r.Steps {
		mark := " "
		if s.Finished {
			mark = "x"
		}
		_, _ = fmt.Fprintf(stderr, "step [%s] %s\n", mark, s.Body)
	}
	for _, name := range r.Unmatched {
		_, _ = fmt.Fprintf(stderr, unmatchedWarning, name)
	}
	return r, nil
}

func Snapshot(ctx context.Context, api API, entity string, eid int, directory, baseURL string, stderr io.Writer) ([]string, error) {
	validID, err := frontmatter.ValidateID(eid)
	if err != nil {
		return nil, err
	}
	if entries, err := os.ReadDir(directory); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("output directory is not empty: %s", directory)
	}
	remote := &Remote{API: api, Entity: entity, ID: validID, BaseURL: baseURL}
	remoteDoc, err := remote.Get(ctx)
	if err != nil {
		return nil, err
	}
	r, err := readable(ctx, remote, remoteDoc, stderr)
	if err != nil {
		return nil, err
	}
	source, attachments := r.Body, r.Attachments
	for _, u := range attachments {
		if transclude.Fold(transclude.UploadName(u)) == "report.md" {
			return nil, errors.New("an attachment is named report.md, like the body")
		}
	}
	if _, isDoc := frontmatter.TextMeta(source); isDoc {
		return nil, errors.New("the remote body starts with elport front matter")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return nil, err
	}
	root, err := fsx.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	if err := root.WriteNewNoClobber("report.md", []byte(source), 0o600); err != nil {
		_ = root.Close()
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("output already exists: %s", filepath.Join(directory, "report.md"))
		}
		return nil, err
	}
	_ = root.Close()
	if _, err := PlaceAttachments(ctx, directory, remote, attachments, ".remote", stderr); err != nil {
		return nil, err
	}
	nameSet := map[string]bool{}
	for _, u := range attachments {
		nameSet[transclude.UploadName(u)] = true
	}
	names := make([]string, 0, len(nameSet))
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)
	written := make([]string, 0, 1+len(names))
	written = append(written, filepath.Join(directory, "report.md"))
	for _, n := range names {
		written = append(written, filepath.Join(directory, n))
	}
	return written, nil
}

func View(ctx context.Context, api API, entity string, eid int, baseURL, outputDir string, stdout, stderr io.Writer) error {
	if outputDir != "" {
		paths, err := Snapshot(ctx, api, entity, eid, outputDir, baseURL, stderr)
		if err != nil {
			return err
		}
		for _, p := range paths {
			if _, err := fmt.Fprintln(stdout, p); err != nil {
				return err
			}
		}
		return nil
	}
	validID, err := frontmatter.ValidateID(eid)
	if err != nil {
		return err
	}
	remote := &Remote{API: api, Entity: entity, ID: validID, BaseURL: baseURL}
	remoteDoc, err := remote.Get(ctx)
	if err != nil {
		return err
	}
	r, err := readable(ctx, remote, remoteDoc, stderr)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(stdout, r.Body); err != nil {
		return err
	}
	nameSet := map[string]bool{}
	for _, u := range r.Used {
		nameSet[transclude.UploadName(u)] = true
	}
	if len(nameSet) > 0 && stderr != nil {
		_, _ = fmt.Fprintf(stderr, "%d attachment(s) shown by file name; -o DIR writes them beside the body\n", len(nameSet))
	}
	return nil
}

func reversibleAttachments(ctx context.Context, api API, entity string, eid int) (*Remote, []transclude.Upload, error) {
	validID, err := frontmatter.ValidateID(eid)
	if err != nil {
		return nil, nil, err
	}
	remote := &Remote{API: api, Entity: entity, ID: validID}
	uploads, err := remote.Uploads(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	return remote, ReversibleUploads(uploads), nil
}

func DownloadVerified(ctx context.Context, remote *Remote, u transclude.Upload) ([]byte, error) {
	data, err := remote.Download(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if want := RemoteSHA256(u); want != "" {
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			return nil, fmt.Errorf("attachment %s failed SHA-256 verification (server %s, downloaded %s)", transclude.UploadName(u), want, got)
		}
	}
	return data, nil
}

func writeAttachment(ctx context.Context, remote *Remote, u transclude.Upload, stdout io.Writer) error {
	data, err := DownloadVerified(ctx, remote, u)
	if err != nil {
		return err
	}
	_, err = stdout.Write(data)
	return err
}

func ViewAttachment(ctx context.Context, api API, entity string, eid int, name string, stdout io.Writer) error {
	remote, attachments, err := reversibleAttachments(ctx, api, entity, eid)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(attachments, func(u transclude.Upload) bool {
		return transclude.Fold(transclude.UploadName(u)) == transclude.Fold(name)
	})
	if idx < 0 {
		names := make([]string, 0, len(attachments))
		for _, u := range attachments {
			names = append(names, transclude.UploadName(u))
		}
		if len(names) == 0 {
			return fmt.Errorf("no attachment named %q on %s/%d (it has no attachments)", name, entity, remote.ID)
		}
		sort.Strings(names)
		return fmt.Errorf("no attachment named %q on %s/%d; available: %s", name, entity, remote.ID, strings.Join(names, ", "))
	}
	return writeAttachment(ctx, remote, attachments[idx], stdout)
}

func ViewAttachmentByID(ctx context.Context, api API, entity string, eid, uploadID int, stdout io.Writer) error {
	remote, attachments, err := reversibleAttachments(ctx, api, entity, eid)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(attachments, func(u transclude.Upload) bool { return u.ID == uploadID })
	if idx < 0 {
		if len(attachments) == 0 {
			return fmt.Errorf("no attachment #%d on %s/%d (it has no attachments)", uploadID, entity, remote.ID)
		}
		avail := make([]string, 0, len(attachments))
		for _, u := range attachments {
			avail = append(avail, fmt.Sprintf("#%d %s", u.ID, transclude.UploadName(u)))
		}
		return fmt.Errorf("no attachment #%d on %s/%d; available: %s", uploadID, entity, remote.ID, strings.Join(avail, ", "))
	}
	return writeAttachment(ctx, remote, attachments[idx], stdout)
}
