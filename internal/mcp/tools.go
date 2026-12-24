package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/youthesame/elport/internal/browse"
	elsync "github.com/youthesame/elport/internal/sync"
)

const (
	defaultListLimit = 25
	maxListLimit     = 100
)

const listDescription = "Search or browse one Entity type. Returns one summary line per Entity with its Entity URL."

const viewDescription = "Read one Entity in a single call: metadata, Entity URL, body (Markdown; HTML entities converted to Markdown), steps, related Entities, comments, " +
	"and Attachment manifest (with upload_id). Supported body-referenced images are inlined automatically (up to 6, 700 KiB total); " +
	"do not call get_attachment for images already marked inlined."

func attachmentDescription(executable string) string {
	var argv bytes.Buffer
	enc := json.NewEncoder(&argv)
	enc.SetEscapeHTML(false)
	_ = enc.Encode([]string{executable, "view", "--profile", "<Profile>", "--attachment-id", "<upload_id>", "<Entity URL>"})
	return "Fetch one Attachment by upload_id (preferred) or name, such as CSV/TSV/JSON/text data or an image not already inlined by view_entity. " +
		"Returns PNG/JPEG/GIF/WebP up to 700 KiB, or UTF-8 text up to 2 MiB (truncated at 128 KiB); " +
		"an Attachment not returned in full (binary, larger, or truncated to a preview) starts with its upload_id, Entity URL, and Profile. " +
		"To read the complete Attachment, fill those three values into this argv and run it as an argument array (not a shell string) " +
		"with stdout redirected to a temporary file: " + strings.TrimSpace(argv.String()) + ". If you cannot run commands, give the user the Entity URL."
}

const revisionsDescription = "List saved body revisions of an Entity, or pass revision_id to read one stored historical body verbatim. eLabFTW does not create a revision on every save."

type listInput struct {
	Entity string   `json:"entity"`
	Scope  string   `json:"scope"`
	Query  string   `json:"query"`
	Tags   []string `json:"tags"`
	Order  string   `json:"order"`
	Sort   string   `json:"sort"`
	Limit  int      `json:"limit"`
	Offset int      `json:"offset"`
}

func listSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"entity": map[string]any{"type": "string", "enum": []string{"experiments", "items"}, "description": "experiments (default) for lab notebook runs, or items for lab resources/inventory (plasmids, reagents, samples, equipment, protocols)."},
			"scope":  map[string]any{"type": "string", "enum": []string{"self", "team", "all"}, "description": "team (default) = readable Entities in the active team; self = only the API key owner's; all = every Entity the account can read."},
			"query":  map[string]any{"type": "string", "description": "Free text or eLabFTW search syntax (author:\"Name\", category:\"Title\", status:\"Title\"). Never use tag: here (HTTP 400); use tags instead."},
			"tags":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Only Entities carrying every one of these tags."},
			"order":  map[string]any{"type": "string", "enum": browse.Orders, "description": "Sort field (server default: id; date = editable Entity date, lastchange = Entity modification time, comment = latest comment posting time)."},
			"sort":   map[string]any{"type": "string", "enum": []string{"asc", "desc"}, "description": "Sort direction (default: desc)."},
			"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": maxListLimit, "description": "Maximum rows per call (default 25, at most 100)."},
			"offset": map[string]any{"type": "integer", "minimum": 0, "description": "Rows to skip, for paging (default 0)."},
		},
		"additionalProperties": false,
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func field(row map[string]any, key string) string {
	v, ok := row[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

func truthy(row map[string]any, key string) bool {
	switch field(row, key) {
	case "1", "true":
		return true
	}
	return false
}

func rowTags(row map[string]any) []string {
	var out []string
	if decoded, ok := row["tags_decoded"].([]any); ok && len(decoded) > 0 {
		for _, item := range decoded {
			if m, ok := item.(map[string]any); ok {
				if t := oneLine(field(m, "tag")); t != "" {
					out = append(out, t)
				}
			}
		}
		return out
	}
	for _, part := range strings.FieldsFunc(field(row, "tags"), func(r rune) bool { return r == '|' || r == ',' }) {
		if t := oneLine(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (s *server) listEntities(ctx context.Context, sess *session, in listInput) (*sdk.CallToolResult, error) {
	entity := in.Entity
	if entity == "" {
		entity = "experiments"
	}
	if entity != "experiments" && entity != "items" {
		return nil, errors.New("entity must be one of: experiments, items")
	}
	scope := in.Scope
	if scope == "" {
		scope = "team"
	}
	scopeID, ok := browse.Scopes[scope]
	if !ok {
		return nil, errors.New("scope must be one of: self, team, all")
	}
	limit := in.Limit
	if limit == 0 {
		limit = defaultListLimit
	}
	if limit < 1 || limit > maxListLimit {
		return nil, fmt.Errorf("limit must be between 1 and %d", maxListLimit)
	}
	if in.Offset < 0 {
		return nil, errors.New("offset must not be negative")
	}
	params := url.Values{}
	params.Set("scope", strconv.Itoa(scopeID))
	params.Set("limit", strconv.Itoa(limit))
	params.Set("offset", strconv.Itoa(in.Offset))
	if in.Query != "" {
		params.Set("q", in.Query)
	}
	if in.Order != "" {
		params.Set("order", in.Order)
	}
	if in.Sort != "" {
		params.Set("sort", in.Sort)
	}
	for _, tag := range in.Tags {
		params.Add("tags[]", tag)
	}
	rows, err := sess.client.Search(ctx, entity, params)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return text(fmt.Sprintf("No %s found (scope %s, offset %d).", entity, scope, in.Offset)), nil
	}
	dateCol := browse.OrderColumns[in.Order]
	if dateCol == "" {
		dateCol = "date"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s (scope %s, offset %d):\n", len(rows), entity, scope, in.Offset)
	for _, row := range rows {
		idStr := field(row, "id")
		parts := []string{"#" + idStr}
		if eid, perr := strconv.Atoi(idStr); perr == nil && eid > 0 {
			parts = append(parts, elsync.EntityURL(sess.client.Root(), entity, eid))
		}
		if when := field(row, dateCol); when != "" {
			parts = append(parts, dateCol+" "+when)
		}
		parts = append(parts, oneLine(field(row, "title")))
		if who := oneLine(field(row, "fullname")); who != "" {
			parts = append(parts, who)
		}
		if cat := oneLine(field(row, "category_title")); cat != "" {
			parts = append(parts, "category: "+cat)
		}
		if st := oneLine(field(row, "status_title")); st != "" {
			parts = append(parts, "status: "+st)
		}
		if tags := rowTags(row); len(tags) > 0 {
			parts = append(parts, "tags: "+strings.Join(tags, ", "))
		}
		if truthy(row, "locked") {
			parts = append(parts, "locked")
		}
		fmt.Fprintf(&b, "- %s\n", strings.Join(parts, " · "))
	}
	if len(rows) >= limit {
		fmt.Fprintf(&b, "More may exist. Repeat the same search with offset %d.\n", in.Offset+limit)
	}
	return text(b.String()), nil
}

type revisionsInput struct {
	ID         entityRef `json:"id"`
	Entity     string    `json:"entity"`
	RevisionID int       `json:"revision_id"`
}

func (s *server) revisions(ctx context.Context, sess *session, in revisionsInput) (*sdk.CallToolResult, error) {
	entity, eid, err := sess.target(in.ID, in.Entity)
	if err != nil {
		return nil, err
	}
	if in.RevisionID < 0 {
		return nil, errors.New("revision_id must not be negative")
	}
	if in.RevisionID > 0 {
		rev, err := sess.client.Revision(ctx, entity, eid, in.RevisionID)
		if err != nil {
			return nil, err
		}
		body, exists := rev["body"]
		if !exists {
			return nil, errors.New("revision response missing body")
		}
		var str string
		switch v := body.(type) {
		case nil:
		case string:
			str = v
		default:
			return nil, errors.New("revision response has non-string body")
		}
		if str == "" {
			return text(fmt.Sprintf("Revision %d of %s/%d has an empty body.", in.RevisionID, entity, eid)), nil
		}
		return text(str), nil
	}
	revs, err := sess.client.Revisions(ctx, entity, eid)
	if err != nil {
		return nil, err
	}
	if len(revs) == 0 {
		return text(fmt.Sprintf("%s/%d has no revisions.", entity, eid)), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d revision(s) of %s/%d (pass revision_id to read one body):\n", len(revs), entity, eid)
	for _, r := range revs {
		fmt.Fprintf(&b, "- revision_id %s · %s · %s\n", field(r, "id"), field(r, "created_at"), oneLine(field(r, "fullname")))
	}
	return text(b.String()), nil
}
