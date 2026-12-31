package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	elsync "github.com/youthesame/elport/internal/sync"
	"github.com/youthesame/elport/internal/transclude"
)

const (
	imageBudget    = 700 << 10
	maxImages      = 6
	imageWorkers   = 4
	inlineDownload = 2 << 20
	textLimit      = 128 << 10
)

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true}

var binaryExts = map[string]bool{
	".zip": true, ".gz": true, ".tgz": true, ".7z": true, ".rar": true, ".pdf": true, ".tif": true, ".tiff": true,
	".xlsx": true, ".xls": true, ".docx": true, ".doc": true, ".pptx": true, ".ppt": true, ".odt": true, ".ods": true,
	".bmp": true, ".heic": true, ".mp4": true, ".mov": true, ".avi": true, ".mp3": true, ".wav": true, ".exe": true,
	".bin": true, ".h5": true, ".hdf5": true, ".npy": true, ".npz": true, ".mat": true, ".sqlite": true, ".db": true,
}

func ext(u transclude.Upload) string {
	return strings.ToLower(path.Ext(transclude.UploadName(u)))
}

func uploadSize(u transclude.Upload) int64 {
	raw := field(u.Extra, "filesize")
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(raw, 64)
		if ferr != nil {
			return 0
		}
		n = int64(f)
	}
	return max(n, 0)
}

func sniffImage(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}

func looksBinary(data []byte) bool {
	for _, magic := range []string{"%PDF-", "PK\x03\x04", "\x1f\x8b", "II*\x00", "MM\x00*", "7z\xbc\xaf", "Rar!"} {
		if bytes.HasPrefix(data, []byte(magic)) {
			return true
		}
	}
	return sniffImage(data) != "" || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
}

func humanSize(n int64) string {
	switch {
	case n <= 0:
		return "size unknown"
	case n < 1024:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
}

type fetched struct {
	data []byte
	mime string
	err  error
}

func fetchImage(ctx context.Context, remote *elsync.Remote, u transclude.Upload) fetched {
	data, err := elsync.DownloadVerified(ctx, remote, u)
	if err != nil {
		return fetched{err: err}
	}
	mime := sniffImage(data)
	if mime == "" {
		return fetched{err: errors.New("content is not a PNG, JPEG, WebP, or GIF image")}
	}
	return fetched{data: data, mime: mime}
}

type viewInput struct {
	ID     entityRef `json:"id"`
	Entity string    `json:"entity"`
	Images *bool     `json:"images"`
}

type inlineImage struct {
	upload transclude.Upload
	data   []byte
	mime   string
}

func (s *server) viewEntity(ctx context.Context, sess *session, in viewInput) (*sdk.CallToolResult, error) {
	entity, eid, err := sess.target(in.ID, in.Entity)
	if err != nil {
		return nil, err
	}
	remote := sess.remote(entity, eid)
	doc, err := remote.Get(ctx)
	if err != nil {
		return nil, err
	}
	r, err := elsync.Inspect(ctx, remote, doc)
	if err != nil {
		return nil, err
	}
	var notes map[int]string
	var images []inlineImage
	if in.Images != nil && !*in.Images {
		notes = map[int]string{}
		for _, u := range r.Used {
			if imageExts[ext(u)] {
				notes[u.ID] = "not inlined: images=false"
			}
		}
	} else {
		notes, images = inlineImages(ctx, remote, r.Used)
	}
	res := text(renderEntity(r, notes))
	for _, img := range images {
		res.Content = append(res.Content,
			&sdk.TextContent{Text: fmt.Sprintf("Attachment upload_id %d: %s", img.upload.ID, transclude.UploadName(img.upload))},
			&sdk.ImageContent{Data: img.data, MIMEType: img.mime})
	}
	return res, nil
}

func inlineImages(ctx context.Context, remote *elsync.Remote, used []transclude.Upload) (map[int]string, []inlineImage) {
	notes := map[int]string{}
	var selected []transclude.Upload
	remaining := int64(imageBudget)
	for _, u := range used {
		if !imageExts[ext(u)] {
			continue
		}
		size := uploadSize(u)
		switch {
		case size > imageBudget:
			notes[u.ID] = "not inlined: exceeds the 700 KiB inline image limit"
		case len(selected) == maxImages:
			notes[u.ID] = fmt.Sprintf("not inlined: at most %d images per view; use get_attachment", maxImages)
		case size > remaining:
			notes[u.ID] = "not inlined: exceeds the 700 KiB image budget; use get_attachment"
		default:
			remaining -= size
			selected = append(selected, u)
		}
	}
	results := make([]fetched, len(selected))
	var wg sync.WaitGroup
	sem := make(chan struct{}, imageWorkers)
	for i, u := range selected {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = fetchImage(ctx, remote, u)
		})
	}
	wg.Wait()
	var images []inlineImage
	total := 0
	for i, u := range selected {
		res := results[i]
		switch {
		case res.err != nil:
			notes[u.ID] = fmt.Sprintf("not inlined: %v", res.err)
		case len(res.data) > imageBudget:
			notes[u.ID] = "not inlined: exceeds the 700 KiB inline image limit"
		case total+len(res.data) > imageBudget:
			notes[u.ID] = "not inlined: exceeds the 700 KiB image budget; use get_attachment"
		default:
			total += len(res.data)
			notes[u.ID] = "inlined"
			images = append(images, inlineImage{upload: u, data: res.data, mime: res.mime})
		}
	}
	return notes, images
}

func renderEntity(r *elsync.ReadableEntity, notes map[int]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", oneLine(r.Title))
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "- %s: %s\n", label, value)
		}
	}
	line("Entity", fmt.Sprintf("%s/%d", r.Entity, r.ID))
	line("Entity URL", r.URL)
	line("Author", oneLine(r.Author))
	line("Date", r.Date)
	line("Modified", r.ModifiedAt)
	line("Category", oneLine(r.Category))
	line("Status", oneLine(r.Status))
	line("Tags", strings.Join(r.Tags, ", "))
	if r.Locked {
		line("Locked", "yes")
	}
	if r.IsHTML {
		line("Format", "HTML (converted to Markdown)")
	} else {
		line("Format", "Markdown")
	}

	if len(r.ExtraFields) > 0 {
		b.WriteString("\n## Extra Fields\n\n")
		for _, ef := range r.ExtraFields {
			fmt.Fprintf(&b, "- %s: %s\n", oneLine(ef.Label), oneLine(ef.Value))
		}
	}

	b.WriteString("\n## Body\n\n----- BEGIN BODY -----\n")
	b.WriteString(r.Body)
	if r.Body != "" && !strings.HasSuffix(r.Body, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("----- END BODY -----\n")

	if len(r.Steps) > 0 {
		b.WriteString("\n## Steps\n\n")
		for _, st := range r.Steps {
			mark := " "
			if st.Finished {
				mark = "x"
			}
			fmt.Fprintf(&b, "- [%s] %s\n", mark, st.Body)
		}
	}
	if len(r.Links) > 0 {
		b.WriteString("\n## Linked Entities\n\n")
		for _, l := range r.Links {
			ref := fmt.Sprintf("%s %s/%s", l.Direction, l.Entity, l.ID)
			if l.URL != "" {
				ref += " (" + l.URL + ")"
			}
			if title := oneLine(l.Title); title != "" {
				fmt.Fprintf(&b, "- %s: %s\n", ref, title)
			} else {
				fmt.Fprintf(&b, "- %s\n", ref)
			}
		}
	}
	if len(r.Compounds) > 0 {
		b.WriteString("\n## Linked Compounds\n\n")
		for _, c := range r.Compounds {
			var parts []string
			if id := oneLine(c.ID); id != "" {
				parts = append(parts, "#"+id)
			}
			if name := oneLine(c.Name); name != "" {
				parts = append(parts, name)
			}
			if formula := oneLine(c.Formula); formula != "" {
				parts = append(parts, formula)
			}
			if cas := oneLine(c.CAS); cas != "" {
				parts = append(parts, "CAS "+cas)
			}
			if smiles := oneLine(c.SMILES); smiles != "" {
				parts = append(parts, "SMILES: "+smiles)
			}
			if len(parts) > 0 {
				fmt.Fprintf(&b, "- %s\n", strings.Join(parts, " · "))
			}
		}
	}
	if len(r.Comments) > 0 {
		b.WriteString("\n## Comments (not part of the body)\n")
		for _, c := range r.Comments {
			edited := ""
			if c.ModifiedAt != "" && c.ModifiedAt != c.CreatedAt {
				edited = " (edited)"
			}
			fmt.Fprintf(&b, "\n### %s · %s%s\n\n%s\n", oneLine(c.Fullname), c.CreatedAt, edited, strings.TrimRight(c.Text, "\n"))
		}
	}

	usedIDs := map[int]bool{}
	for _, u := range r.Used {
		usedIDs[u.ID] = true
	}
	b.WriteString("\n## Attachments\n\n")
	if len(r.Attachments) == 0 {
		b.WriteString("No visible Attachments.\n")
	}
	for _, u := range r.Attachments {
		status := "not referenced in the body"
		if usedIDs[u.ID] {
			status = "referenced in the body"
		}
		if note := notes[u.ID]; note != "" {
			status += "; " + note
		}
		parts := []string{fmt.Sprintf("upload_id %d", u.ID), transclude.UploadName(u), humanSize(uploadSize(u))}
		if c := oneLine(field(u.Extra, "comment")); c != "" {
			parts = append(parts, "comment: "+c)
		}
		parts = append(parts, status)
		fmt.Fprintf(&b, "- %s\n", strings.Join(parts, " · "))
	}
	if len(r.Unmatched) > 0 {
		b.WriteString("\nAttachment URLs in the body that match none of this Entity's Attachments (left as URLs): " + strings.Join(r.Unmatched, ", ") + "\n")
	}
	return b.String()
}

type attachmentInput struct {
	ID       entityRef `json:"id"`
	Entity   string    `json:"entity"`
	UploadID int       `json:"upload_id"`
	Name     string    `json:"name"`
}

func (s *server) getAttachment(ctx context.Context, sess *session, in attachmentInput) (*sdk.CallToolResult, error) {
	if in.UploadID <= 0 && strings.TrimSpace(in.Name) == "" {
		return nil, errors.New("give upload_id (from the view_entity manifest) or name")
	}
	entity, eid, err := sess.target(in.ID, in.Entity)
	if err != nil {
		return nil, err
	}
	remote := sess.remote(entity, eid)
	uploads, err := remote.Uploads(ctx, nil)
	if err != nil {
		return nil, err
	}
	attachments := elsync.ReversibleUploads(uploads)
	var match *transclude.Upload
	for i, u := range attachments {
		if in.UploadID > 0 && u.ID != in.UploadID {
			continue
		}
		if in.Name != "" && transclude.Fold(transclude.UploadName(u)) != transclude.Fold(in.Name) {
			continue
		}
		match = &attachments[i]
		break
	}
	if match == nil {
		avail := make([]string, 0, len(attachments))
		for _, u := range attachments {
			avail = append(avail, fmt.Sprintf("upload_id %d %s", u.ID, transclude.UploadName(u)))
		}
		if len(avail) == 0 {
			return nil, fmt.Errorf("%s/%d has no visible Attachments", entity, eid)
		}
		return nil, fmt.Errorf("no matching Attachment on %s/%d; available: %s", entity, eid, strings.Join(avail, ", "))
	}
	u := *match
	name := oneLine(transclude.UploadName(u))
	label := fmt.Sprintf("Attachment upload_id %d: %s", u.ID, name)
	facts := fmt.Sprintf("Attachment upload_id %d\nEntity URL: %s\nProfile: %s\nName: %s\n", u.ID, elsync.EntityURL(sess.client.Root(), entity, eid), sess.profile, name)
	size := uploadSize(u)
	fallback := func(reason string) *sdk.CallToolResult {
		return text(facts + reason)
	}

	if imageExts[ext(u)] && size <= imageBudget {
		got := fetchImage(ctx, remote, u)
		switch {
		case got.err != nil:
			return nil, got.err
		case len(got.data) <= imageBudget:
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: label}, &sdk.ImageContent{Data: got.data, MIMEType: got.mime}}}, nil
		default:
			return fallback(fmt.Sprintf("Not returned inline: the image is %s, above the 700 KiB inline limit.", humanSize(int64(len(got.data))))), nil
		}
	}
	if imageExts[ext(u)] {
		return fallback(fmt.Sprintf("Not returned inline: the image is %s, above the 700 KiB inline limit.", humanSize(size))), nil
	}
	if binaryExts[ext(u)] {
		return fallback("Not returned inline: this Attachment type is binary."), nil
	}
	if size > inlineDownload {
		return fallback(fmt.Sprintf("Not returned inline: the Attachment is %s, above the 2 MiB inline limit.", humanSize(size))), nil
	}
	data, err := elsync.DownloadVerified(ctx, remote, u)
	if err != nil {
		return nil, err
	}
	if len(data) > inlineDownload {
		return fallback(fmt.Sprintf("Not returned inline: the Attachment is %s, above the 2 MiB inline limit.", humanSize(int64(len(data))))), nil
	}
	if mime := sniffImage(data); mime != "" {
		if len(data) <= imageBudget {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: label}, &sdk.ImageContent{Data: data, MIMEType: mime}}}, nil
		}
		return fallback(fmt.Sprintf("Not returned inline: the image is %s, above the 700 KiB inline limit.", humanSize(int64(len(data))))), nil
	}
	if looksBinary(data) {
		return fallback("Not returned inline: the content is binary, not UTF-8 text."), nil
	}
	if len(data) <= textLimit {
		return text(label + "\n\n" + string(data)), nil
	}
	cut := textLimit
	for cut > 0 && !utf8.RuneStart(data[cut]) {
		cut--
	}
	return text(fmt.Sprintf("%s[truncated: showing %d of %d bytes]\n\n%s", facts, cut, len(data), data[:cut])), nil
}
