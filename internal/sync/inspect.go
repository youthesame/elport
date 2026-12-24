package sync

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/youthesame/elport/internal/render"
	"github.com/youthesame/elport/internal/transclude"
)

type Step struct {
	Finished bool
	Body     string
}

type EntityLink struct {
	Direction string
	Entity    string
	ID        string
	Title     string
}

type EntityComment struct {
	Fullname   string
	CreatedAt  string
	ModifiedAt string
	Text       string
}

type ReadableEntity struct {
	Entity      string
	ID          int
	URL         string
	Title       string
	Author      string
	Date        string
	ModifiedAt  string
	Category    string
	Status      string
	Tags        []string
	Locked      bool
	IsHTML      bool
	Body        string
	Steps       []Step
	Links       []EntityLink
	Comments    []EntityComment
	Used        []transclude.Upload
	Attachments []transclude.Upload
	Unmatched   []string
	uploads     []transclude.Upload
}

func Inspect(ctx context.Context, remote *Remote, remoteDoc map[string]any) (*ReadableEntity, error) {
	uploads, err := remote.Uploads(ctx, remoteDoc)
	if err != nil {
		return nil, err
	}
	body := strField(remoteDoc, "body")
	isHTML := IsHTML(remoteDoc)
	if isHTML {
		if md, merr := render.HTMLToMarkdown(body, remote.BaseURL); merr == nil {
			body = md
		} else {
			body = transclude.ReadableHTML(body)
		}
	}
	body = transclude.AbsoluteLinks(body, remote.BaseURL)
	attachments := ReversibleUploads(uploads)
	source, used := transclude.Reverse(body, attachments, remote.BaseURL)
	return &ReadableEntity{
		Entity:      remote.Entity,
		ID:          remote.ID,
		URL:         EntityURL(remote.BaseURL, remote.Entity, remote.ID),
		Title:       strField(remoteDoc, "title"),
		Author:      strField(remoteDoc, "fullname"),
		Date:        strField(remoteDoc, "date"),
		ModifiedAt:  strField(remoteDoc, "modified_at"),
		Category:    firstField(remoteDoc, "category_title", "category"),
		Status:      firstField(remoteDoc, "status_title", "status"),
		Tags:        TagList(remoteDoc),
		Locked:      truthyField(remoteDoc, "locked"),
		IsHTML:      isHTML,
		Body:        source,
		Steps:       stepsOf(remoteDoc),
		Links:       linksOf(remoteDoc),
		Comments:    commentsOf(remoteDoc),
		Used:        used,
		Attachments: attachments,
		Unmatched:   transclude.UnmatchedDownloadURLs(body, uploads, remote.BaseURL),
		uploads:     uploads,
	}, nil
}

func firstField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := strField(m, k); v != "" {
			return v
		}
	}
	return ""
}

func mapsOf(raw any) []map[string]any {
	list, _ := raw.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func linksOf(remoteDoc map[string]any) []EntityLink {
	var out []EntityLink
	for _, dir := range []struct {
		label  string
		prefix string
	}{
		{"links to", ""},
		{"linked from", "related_"},
	} {
		for _, entity := range []string{"experiments", "items"} {
			for _, link := range mapsOf(remoteDoc[dir.prefix+entity+"_links"]) {
				out = append(out, EntityLink{Direction: dir.label, Entity: entity, ID: strField(link, "entityid"), Title: strField(link, "title")})
			}
		}
	}
	return out
}

type stepEntry struct {
	hasOrder bool
	order    int
	index    int
	step     Step
}

func parseStepOrdering(raw any) (int, bool) {
	switch x := raw.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	default:
		if num, ok := raw.(interface{ Int64() (int64, error) }); ok {
			if n, err := num.Int64(); err == nil {
				return int(n), true
			}
		}
	}
	return 0, false
}

func stepsOf(remoteDoc map[string]any) []Step {
	var entries []stepEntry
	for idx, step := range mapsOf(remoteDoc["steps"]) {
		text := strings.Join(strings.Fields(strField(step, "body")), " ")
		if text == "" {
			continue
		}
		ord, hasOrd := parseStepOrdering(step["ordering"])
		entries = append(entries, stepEntry{hasOrder: hasOrd, order: ord, index: idx, step: Step{Finished: truthyField(step, "finished"), Body: text}})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].hasOrder != entries[j].hasOrder {
			return entries[i].hasOrder
		}
		if entries[i].hasOrder && entries[i].order != entries[j].order {
			return entries[i].order < entries[j].order
		}
		return entries[i].index < entries[j].index
	})
	out := make([]Step, len(entries))
	for i, e := range entries {
		out[i] = e.step
	}
	return out
}

func commentsOf(remoteDoc map[string]any) []EntityComment {
	var out []EntityComment
	for _, c := range mapsOf(remoteDoc["comments"]) {
		out = append(out, EntityComment{
			Fullname:   strField(c, "fullname"),
			CreatedAt:  strField(c, "created_at"),
			ModifiedAt: strField(c, "modified_at"),
			Text:       strField(c, "comment"),
		})
	}
	return out
}
