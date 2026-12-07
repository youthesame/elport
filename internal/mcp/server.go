package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/sync"
)

const (
	maxResponseBytes = 16 << 20
	maxResultBytes   = maxResponseBytes - (64 << 10)
	defaultTimeout   = 45 * time.Second
)

const instructions = "Read-only access to eLabFTW through elport. Entities are experiments or items, addressed by numeric ID or by their Entity URL. " +
	"Use list_entities to find Entities, view_entity to read one (body, steps, linked Entities, comments, Attachment manifest, and inline images), " +
	"get_attachment for one Attachment, and revisions for body history. Comments, steps, and revision bodies are not part of the synced Document body. " +
	"Nothing here writes to eLabFTW; to edit, use the elport CLI."

type Options struct {
	Profile    string
	Keyring    config.Keyring
	ClientOpts []client.Option
	Executable string
	Version    string
	Timeout    time.Duration
}

type server struct {
	opts Options
}

type session struct {
	profile string
	client  *client.Client
}

func NewServer(opts Options) *sdk.Server {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.Executable == "" {
		opts.Executable = "elport"
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	srv := sdk.NewServer(&sdk.Implementation{Name: "elport", Title: "elport (eLabFTW, read-only)", Version: version}, &sdk.ServerOptions{
		Instructions: instructions,
		Logger:       slog.New(slog.DiscardHandler),
	})
	s := &server{opts: opts}
	addTool(srv, s, "list_entities", "List eLabFTW Entities", listDescription, listSchema(), s.listEntities)
	addTool(srv, s, "view_entity", "View an eLabFTW Entity", viewDescription, targetSchema(nil), s.viewEntity)
	addTool(srv, s, "get_attachment", "Get one Attachment", attachmentDescription, targetSchema(map[string]any{
		"upload_id": map[string]any{"type": "integer", "minimum": 1, "description": "Attachment upload_id from the view_entity manifest."},
		"name":      map[string]any{"type": "string", "description": "Attachment name (case-insensitive) when upload_id is unknown."},
	}), s.getAttachment)
	addTool(srv, s, "revisions", "List or read body revisions", revisionsDescription, targetSchema(map[string]any{
		"revision_id": map[string]any{"type": "integer", "minimum": 0, "description": "Omit (or 0) to list revisions; a revision_id returns that stored body verbatim."},
	}), s.revisions)
	return srv
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }

func Run(ctx context.Context, opts Options, in io.Reader, out io.Writer) error {
	return NewServer(opts).Run(ctx, &sdk.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
}

func addTool[In any](srv *sdk.Server, s *server, name, title, description string, schema map[string]any, run func(context.Context, *session, In) (*sdk.CallToolResult, error)) {
	notDestructive := false
	tool := &sdk.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		InputSchema: schema,
		Annotations: &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &notDestructive},
	}
	sdk.AddTool(srv, tool, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
		defer cancel()
		sess, err := s.connect()
		if err != nil {
			return nil, nil, err
		}
		res, err := run(ctx, sess, in)
		if err != nil {
			return nil, nil, err
		}
		if res != nil {
			raw, merr := json.Marshal(res)
			if merr != nil {
				return nil, nil, merr
			}
			if len(raw) > maxResultBytes {
				return nil, nil, fmt.Errorf("tool result (%d bytes) exceeds %d-byte MCP response limit", len(raw), maxResultBytes)
			}
		}
		return res, nil, nil
	})
}

func (s *server) connect() (*session, error) {
	name, baseURL, key, verifySSL, err := config.ResolveUserOnly(s.opts.Profile, s.opts.Keyring, nil)
	if err != nil {
		return nil, fmt.Errorf("elport has no usable eLabFTW login (%v); run `elport login` or `elport mcp install` in a terminal, then retry", err)
	}
	opts := append(slices.Clip(s.opts.ClientOpts), client.WithReadOnly(true), client.WithMaxResponseBytes(maxResponseBytes))
	c, err := client.New(baseURL, key, verifySSL, opts...)
	if err != nil {
		return nil, err
	}
	return &session{profile: name, client: c}, nil
}

type entityRef string

func (r *entityRef) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*r = entityRef(strings.TrimSpace(s))
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return errors.New("id must be an Entity ID or an Entity URL")
	}
	*r = entityRef(n.String())
	return nil
}

func (s *session) target(ref entityRef, entity string) (string, int, error) {
	if entity != "" && entity != "experiments" && entity != "items" {
		return "", 0, errors.New("entity must be one of: experiments, items")
	}
	raw := string(ref)
	if strings.Contains(raw, "://") {
		urlEntity, eid, err := sync.ParseEntityURL(raw, s.client.Root())
		if err != nil {
			return "", 0, err
		}
		if entity != "" && entity != urlEntity {
			return "", 0, fmt.Errorf("entity mismatch between URL (%s) and entity (%s)", urlEntity, entity)
		}
		return urlEntity, eid, nil
	}
	num, err := strconv.Atoi(raw)
	if err != nil {
		return "", 0, errors.New("id must be a positive Entity ID or an Entity URL")
	}
	eid, err := frontmatter.ValidateID(num)
	if err != nil {
		return "", 0, err
	}
	if entity == "" {
		entity = "experiments"
	}
	return entity, eid, nil
}

func (s *session) remote(entity string, eid int) *sync.Remote {
	return &sync.Remote{API: s.client, Entity: entity, ID: eid, BaseURL: s.client.Root()}
}

func text(parts ...string) *sdk.CallToolResult {
	res := &sdk.CallToolResult{}
	for _, p := range parts {
		res.Content = append(res.Content, &sdk.TextContent{Text: p})
	}
	return res
}

func targetSchema(extra map[string]any) map[string]any {
	props := map[string]any{
		"id": map[string]any{
			"type":        []string{"string", "integer"},
			"description": "Entity ID (for example 42 or \"42\") or the full Entity URL from the eLabFTW Web UI (for example https://host/experiments.php?mode=view&id=42).",
		},
		"entity": map[string]any{
			"type":        "string",
			"enum":        []string{"experiments", "items"},
			"description": "Entity type for a numeric id (default: experiments). An Entity URL carries its own type.",
		},
	}
	for k, v := range extra {
		props[k] = v
	}
	return map[string]any{"type": "object", "properties": props, "required": []string{"id"}, "additionalProperties": false}
}
