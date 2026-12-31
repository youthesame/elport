package sync

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/youthesame/elport/internal/render"
	"github.com/youthesame/elport/internal/transclude"
)

type ExtraField struct {
	Label string
	Value string
}

type Step struct {
	Finished bool
	Body     string
}

type EntityLink struct {
	Direction string
	Entity    string
	ID        string
	URL       string
	Title     string
}

type EntityCompound struct {
	ID      string
	Name    string
	Formula string
	CAS     string
	SMILES  string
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
	ExtraFields []ExtraField
	Body        string
	Steps       []Step
	Links       []EntityLink
	Compounds   []EntityCompound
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
		ExtraFields: extraFieldsOf(remoteDoc),
		Body:        source,
		Steps:       stepsOf(remoteDoc),
		Links:       linksOf(remoteDoc, remote.BaseURL),
		Compounds:   compoundsOf(remoteDoc),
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

func linksOf(remoteDoc map[string]any, baseURL string) []EntityLink {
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
				idStr := strField(link, "entityid")
				var linkURL string
				if idInt, err := strconv.Atoi(strings.TrimSpace(idStr)); err == nil && idInt > 0 {
					linkURL = EntityURL(baseURL, entity, idInt)
				}
				out = append(out, EntityLink{Direction: dir.label, Entity: entity, ID: idStr, URL: linkURL, Title: strField(link, "title")})
			}
		}
	}
	return out
}

type extraEntry struct {
	hasPos bool
	pos    int
	field  ExtraField
}

func extraFieldsOf(remoteDoc map[string]any) []ExtraField {
	raw := strings.TrimSpace(strField(remoteDoc, "metadata"))
	if raw == "" {
		return nil
	}
	var meta map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&meta); err != nil {
		return nil
	}
	rawFields, ok := meta["extra_fields"].(map[string]any)
	if !ok || len(rawFields) == 0 {
		return nil
	}
	var entries []extraEntry
	for label, item := range rawFields {
		if strings.TrimSpace(label) == "" {
			continue
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		val := formatExtraValue(m["value"])
		if val == "" {
			continue
		}
		if unit := strings.TrimSpace(strField(m, "unit")); unit != "" {
			val += " " + unit
		}
		pos, hasPos := intField(m, "position")
		entries = append(entries, extraEntry{hasPos: hasPos, pos: pos, field: ExtraField{Label: label, Value: val}})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].hasPos != entries[j].hasPos {
			return entries[i].hasPos
		}
		if entries[i].hasPos && entries[i].pos != entries[j].pos {
			return entries[i].pos < entries[j].pos
		}
		return entries[i].field.Label < entries[j].field.Label
	})
	out := make([]ExtraField, len(entries))
	for i, e := range entries {
		out[i] = e.field
	}
	return out
}

func formatExtraScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case bool:
		if !x {
			return ""
		}
		return "true"
	case json.Number:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func formatExtraValue(v any) string {
	switch x := v.(type) {
	case []any:
		var parts []string
		for _, item := range x {
			if s := formatExtraScalar(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return formatExtraScalar(v)
	}
}

func compoundsOf(remoteDoc map[string]any) []EntityCompound {
	var out []EntityCompound
	for _, c := range mapsOf(remoteDoc["compounds_links"]) {
		ec := EntityCompound{
			ID:      strings.TrimSpace(strField(c, "id")),
			Name:    strings.TrimSpace(strField(c, "name")),
			Formula: strings.TrimSpace(strField(c, "molecular_formula")),
			CAS:     strings.TrimSpace(strField(c, "cas_number")),
			SMILES:  strings.TrimSpace(strField(c, "smiles")),
		}
		if ec.ID == "" && ec.Name == "" && ec.Formula == "" && ec.CAS == "" && ec.SMILES == "" {
			continue
		}
		out = append(out, ec)
	}
	return out
}

type stepEntry struct {
	hasOrder bool
	order    int
	index    int
	step     Step
}

func stepsOf(remoteDoc map[string]any) []Step {
	var entries []stepEntry
	for idx, step := range mapsOf(remoteDoc["steps"]) {
		text := strings.Join(strings.Fields(strField(step, "body")), " ")
		if text == "" {
			continue
		}
		ord, hasOrd := intField(step, "ordering")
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
