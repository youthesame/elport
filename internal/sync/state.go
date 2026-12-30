package sync

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/state"
	"github.com/youthesame/elport/internal/transclude"
)

type entityLink struct {
	entity string
	id     int
}

type savedState struct {
	RemoteBase      *RemoteBody
	LocalBase       *LocalBody
	OutgoingBase    *string
	PendingRemote   *RemoteBody
	PendingLocal    *string
	PendingOutgoing *string
	PendingBody     *string
	Links           []entityLink
	DocLinks        map[string]map[string]string
	MetaBase        map[string]any
	RemotePaths     []string
	AttachmentURLs  []string
	ContentType     int
	PendingCreate   bool
	BodySent        bool
	PendingBodyCT   int
	PendingRemoteCT int
	Path            string
	extra           map[string]any
}

func loadState(baseURL, entity string, eid int) (*savedState, error) {
	raw, err := state.Load(baseURL, entity, strconv.Itoa(eid))
	if err != nil {
		return nil, err
	}
	return savedStateFromMap(raw), nil
}

func SaveState(baseURL, entity string, eid int, docPath string, data map[string]any) error {
	out := maps.Clone(data)
	if out == nil {
		out = map[string]any{}
	}
	out["base_url"] = strings.TrimRight(baseURL, "/")
	out["entity"] = entity
	out["id"] = eid
	if docPath != "" {
		out["path"] = transclude.ResolveNonStrict(docPath)
	}
	return state.Save(baseURL, entity, strconv.Itoa(eid), out)
}

func saveState(baseURL, entity string, eid int, docPath string, s *savedState) error {
	return SaveState(baseURL, entity, eid, docPath, s.toMap())
}

func MarkCreated(baseURL, entity string, eid int, docPath string, contentType int) error {
	return saveState(baseURL, entity, eid, docPath, newCreatedState(contentType))
}

func SavedContentType(saved map[string]any) int {
	return savedStateFromMap(saved).ContentType
}

func HasBase(saved map[string]any) bool {
	return savedStateFromMap(saved).hasBase()
}

func CheckWorkingCopy(saved map[string]any, docPath, entity string, eid int) error {
	return checkWorkingCopy(savedStateFromMap(saved), docPath, entity, eid)
}

func newCreatedState(contentType int) *savedState {
	if contentType != 1 && contentType != 2 {
		contentType = 1
	}
	emptyRemote := RemoteBody("")
	emptyLocal := LocalBody("")
	return &savedState{
		RemoteBase:    &emptyRemote,
		LocalBase:     &emptyLocal,
		MetaBase:      map[string]any{},
		ContentType:   contentType,
		PendingCreate: true,
		BodySent:      false,
	}
}

func syncedState(
	remoteBase RemoteBody,
	localBase LocalBody,
	outgoingBase string,
	metaBase map[string]any,
	contentType int,
	docLinks map[string]map[string]string,
	links []entityLink,
	attachmentURLs []string,
	remotePaths []string,
) *savedState {
	if metaBase == nil {
		metaBase = map[string]any{}
	} else {
		metaBase = maps.Clone(metaBase)
	}
	var attURLs []string
	if contentType == 1 && len(attachmentURLs) > 0 {
		attURLs = slices.Clone(attachmentURLs)
	}
	return &savedState{
		RemoteBase:     &remoteBase,
		LocalBase:      &localBase,
		OutgoingBase:   &outgoingBase,
		MetaBase:       metaBase,
		ContentType:    contentType,
		DocLinks:       docLinks,
		Links:          slices.Clone(links),
		AttachmentURLs: attURLs,
		RemotePaths:    slices.Clone(remotePaths),
	}
}

func savedStateFromMap(raw map[string]any) *savedState {
	s := &savedState{}
	for k, v := range raw {
		switch k {
		case "remote_base":
			rb := RemoteBody(strField(raw, "remote_base"))
			s.RemoteBase = &rb
		case "local_base":
			lb := LocalBody(strField(raw, "local_base"))
			s.LocalBase = &lb
		case "outgoing_base":
			ob := strField(raw, "outgoing_base")
			s.OutgoingBase = &ob
		case "pending_remote":
			pr := RemoteBody(strField(raw, "pending_remote"))
			s.PendingRemote = &pr
		case "pending_local":
			pl := strField(raw, "pending_local")
			s.PendingLocal = &pl
		case "pending_outgoing":
			po := strField(raw, "pending_outgoing")
			s.PendingOutgoing = &po
		case "pending_body":
			pb := strField(raw, "pending_body")
			s.PendingBody = &pb
		case "links":
			s.Links = parseEntityLinks(v)
		case "doc_links":
			s.DocLinks = parseDocLinks(v)
		case "meta_base":
			if m, ok := v.(map[string]any); ok && m != nil {
				s.MetaBase = maps.Clone(m)
			}
		case "remote_paths":
			s.RemotePaths = parseStringSlice(v)
		case "attachment_urls":
			s.AttachmentURLs = parseStringSlice(v)
		case "content_type":
			if ct, ok := anyToInt(v); ok {
				s.ContentType = ct
			}
		case "pending_create":
			s.PendingCreate = truthyField(raw, "pending_create")
		case "body_sent":
			s.BodySent = truthyField(raw, "body_sent")
		case "pending_body_ct":
			if ct, ok := anyToInt(v); ok {
				s.PendingBodyCT = ct
			}
		case "pending_remote_ct":
			if ct, ok := anyToInt(v); ok {
				s.PendingRemoteCT = ct
			}
		case "path":
			s.Path = strField(raw, "path")
		default:
			if s.extra == nil {
				s.extra = map[string]any{}
			}
			s.extra[k] = v
		}
	}
	return s
}

func (s *savedState) toMap() map[string]any {
	out := maps.Clone(s.extra)
	if out == nil {
		out = make(map[string]any, 16)
	}
	if s.RemoteBase != nil {
		out["remote_base"] = string(*s.RemoteBase)
	}
	if s.LocalBase != nil {
		out["local_base"] = string(*s.LocalBase)
	}
	if s.OutgoingBase != nil {
		out["outgoing_base"] = *s.OutgoingBase
	}
	if s.PendingRemote != nil {
		out["pending_remote"] = string(*s.PendingRemote)
	}
	if s.PendingLocal != nil {
		out["pending_local"] = *s.PendingLocal
	}
	if s.PendingOutgoing != nil {
		out["pending_outgoing"] = *s.PendingOutgoing
	}
	if s.PendingBody != nil {
		out["pending_body"] = *s.PendingBody
	}
	if len(s.Links) > 0 {
		links := make([][]any, len(s.Links))
		for i, link := range s.Links {
			links[i] = []any{link.entity, link.id}
		}
		out["links"] = links
	}
	if len(s.DocLinks) > 0 {
		out["doc_links"] = s.DocLinks
	}
	if s.MetaBase != nil {
		out["meta_base"] = maps.Clone(s.MetaBase)
	}
	if len(s.RemotePaths) > 0 {
		out["remote_paths"] = slices.Clone(s.RemotePaths)
	}
	if len(s.AttachmentURLs) > 0 {
		out["attachment_urls"] = slices.Clone(s.AttachmentURLs)
	}
	if s.ContentType != 0 {
		out["content_type"] = s.ContentType
	}
	if s.PendingCreate {
		out["pending_create"] = true
		out["body_sent"] = s.BodySent
	} else if s.BodySent {
		out["body_sent"] = true
	}
	if s.PendingBodyCT != 0 {
		out["pending_body_ct"] = s.PendingBodyCT
	}
	if s.PendingRemoteCT != 0 {
		out["pending_remote_ct"] = s.PendingRemoteCT
	}
	if s.Path != "" {
		out["path"] = s.Path
	}
	return out
}

func (s *savedState) hasBase() bool {
	return s.RemoteBase != nil || s.LocalBase != nil
}

func (s *savedState) baseContentType() int {
	if s.ContentType == 1 || s.ContentType == 2 {
		return s.ContentType
	}
	return 2
}

func (s *savedState) pendingRemoteContentType() int {
	if s.PendingRemoteCT == 1 || s.PendingRemoteCT == 2 {
		return s.PendingRemoteCT
	}
	return 2
}

func (s *savedState) pendingBodyContentType() int {
	if s.PendingBodyCT == 1 || s.PendingBodyCT == 2 {
		return s.PendingBodyCT
	}
	return s.baseContentType()
}

func (s *savedState) remoteBase() RemoteBody {
	if s.RemoteBase == nil {
		return ""
	}
	return *s.RemoteBase
}

func (s *savedState) localBase() LocalBody {
	if s.LocalBase == nil {
		return ""
	}
	return *s.LocalBase
}

func (s *savedState) pendingRemote() RemoteBody {
	if s.PendingRemote == nil {
		return ""
	}
	return *s.PendingRemote
}

func (s *savedState) canResume(remoteBody RemoteBody, curCT int, baseURL string) bool {
	if !s.hasBase() || !s.PendingCreate || !s.BodySent || s.PendingRemote != nil || s.PendingBody == nil {
		return false
	}
	return remoteMatchesBase(remoteBody, RemoteBody(*s.PendingBody), curCT, s.pendingBodyContentType(), baseURL)
}

func (s *savedState) provisionalState(sent string, targetCT int, remembered []string) *savedState {
	emptyRemote := RemoteBody("")
	emptyLocal := LocalBody("")
	next := &savedState{
		RemoteBase:      &emptyRemote,
		LocalBase:       &emptyLocal,
		MetaBase:        map[string]any{},
		ContentType:     targetCT,
		PendingCreate:   true,
		BodySent:        true,
		PendingBody:     &sent,
		PendingBodyCT:   targetCT,
		RemotePaths:     slices.Clone(remembered),
		PendingRemote:   s.PendingRemote,
		PendingLocal:    s.PendingLocal,
		PendingOutgoing: s.PendingOutgoing,
	}
	if s.PendingRemote != nil {
		next.PendingRemoteCT = s.pendingRemoteContentType()
	}
	return next
}

func (s *savedState) withConflict(remoteBody RemoteBody, remoteCT int, remoteSource, remoteOutgoing string, remembered []string) *savedState {
	next := *s
	next.PendingRemote = &remoteBody
	next.PendingRemoteCT = remoteCT
	next.PendingLocal = &remoteSource
	next.PendingOutgoing = &remoteOutgoing
	next.PendingCreate = false
	next.BodySent = false
	next.PendingBody = nil
	next.PendingBodyCT = 0
	if len(remembered) > 0 {
		next.RemotePaths = slices.Clone(remembered)
	}
	return &next
}

func (s *savedState) promotePending(remoteSource string, remembered []string) *savedState {
	if s.PendingRemote == nil {
		return nil
	}
	next := *s
	next.RemoteBase = s.PendingRemote
	lb := LocalBody(remoteSource)
	if s.PendingLocal != nil {
		lb = LocalBody(*s.PendingLocal)
	}
	next.LocalBase = &lb
	next.OutgoingBase = s.PendingOutgoing
	next.ContentType = s.pendingRemoteContentType()
	next.PendingRemote = nil
	next.PendingRemoteCT = 0
	next.PendingLocal = nil
	next.PendingOutgoing = nil
	next.PendingCreate = false
	next.BodySent = false
	next.PendingBody = nil
	next.PendingBodyCT = 0
	if len(remembered) > 0 {
		next.RemotePaths = slices.Clone(remembered)
	}
	return &next
}

func (s *savedState) withMetaBase(metaBase map[string]any) *savedState {
	next := *s
	if metaBase == nil {
		next.MetaBase = map[string]any{}
	} else {
		next.MetaBase = maps.Clone(metaBase)
	}
	return &next
}

func checkWorkingCopy(saved *savedState, docPath, entity string, eid int) error {
	if saved.Path == "" {
		return nil
	}
	recorded := saved.Path
	if matchesRecordedPath(recorded, transclude.ResolveNonStrict(docPath)) {
		return nil
	}
	raw, err := os.ReadFile(recorded)
	if err != nil || !utf8.Valid(raw) {
		return nil
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	meta, _, err := frontmatter.Parse(normalized)
	if err != nil || !meta.Has("id") {
		return nil
	}
	otherID, err := frontmatter.ValidateID(meta.Values["id"])
	if err != nil {
		return nil
	}
	otherEntity := entity
	if e, ok := meta.Values["entity"].(string); ok && e != "" {
		otherEntity = e
	}
	if otherID == eid && otherEntity == entity {
		return fmt.Errorf("%s/%d is tracked at %s; work there, or delete one of the copies", entity, eid, recorded)
	}
	return nil
}

func editedMeta(meta frontmatter.Meta, saved *savedState) map[string]any {
	if saved.MetaBase == nil {
		return maps.Clone(meta.Values)
	}
	syncedSet := map[string]bool{}
	for _, k := range SyncedMetaKeys {
		syncedSet[k] = true
	}
	out := map[string]any{}
	for k, v := range meta.Values {
		if !syncedSet[k] || !SameMeta(v, saved.MetaBase[k]) {
			out[k] = v
		}
	}
	return out
}

func parseStringSlice(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func parseDocLinks(v any) map[string]map[string]string {
	raw, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]map[string]string, len(raw))
	for sent, val := range raw {
		fm, ok := val.(map[string]any)
		if !ok {
			continue
		}
		inner := make(map[string]string, len(fm))
		for fam, dst := range fm {
			if s, ok := dst.(string); ok {
				inner[fam] = s
			}
		}
		out[sent] = inner
	}
	return out
}

func parseEntityLinks(v any) []entityLink {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]entityLink, 0, len(raw))
	for _, item := range raw {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			continue
		}
		ent, ok := pair[0].(string)
		if !ok {
			continue
		}
		id, ok := anyToInt(pair[1])
		if !ok {
			continue
		}
		out = append(out, entityLink{entity: ent, id: id})
	}
	return out
}
