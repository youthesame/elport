package sync

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestSavedStateAbsentVsEmptySemanticsAndExtraPreservation(t *testing.T) {
	empty := savedStateFromMap(nil)
	if empty == nil || empty.hasBase() || empty.baseContentType() != 2 {
		t.Fatalf("savedStateFromMap(nil) = %#v, want empty state with no base and default markdown CT", empty)
	}

	raw := map[string]any{
		"remote_base":    "",
		"local_base":     "",
		"pending_remote": "",
		"meta_base":      map[string]any{},
		"links":          []any{[]any{"experiments", json.Number("7")}, []any{"items", float64(9)}},
		"future_field":   map[string]any{"nested": true},
		"working_copy":   "/tmp/legacy/report.md",
	}
	s := savedStateFromMap(raw)
	if !s.hasBase() {
		t.Fatal("empty string remote_base/local_base must count as having a base")
	}
	if s.OutgoingBase != nil {
		t.Fatalf("absent outgoing_base decoded as non-nil: %q", *s.OutgoingBase)
	}
	if s.PendingRemote == nil || *s.PendingRemote != "" {
		t.Fatalf("empty pending_remote lost distinction: %#v", s.PendingRemote)
	}
	if s.PendingLocal != nil || s.PendingOutgoing != nil || s.PendingBody != nil {
		t.Fatalf("absent pending_* keys decoded as non-nil: %#v", s)
	}
	if s.MetaBase == nil || len(s.MetaBase) != 0 {
		t.Fatalf("empty meta_base = %#v, want non-nil empty map", s.MetaBase)
	}
	wantLinks := []entityLink{{entity: "experiments", id: 7}, {entity: "items", id: 9}}
	if !reflect.DeepEqual(s.Links, wantLinks) {
		t.Fatalf("Links = %#v, want %#v", s.Links, wantLinks)
	}

	out := s.toMap()
	for _, key := range []string{"remote_base", "local_base", "pending_remote", "meta_base", "future_field", "working_copy"} {
		if _, ok := out[key]; !ok {
			t.Errorf("toMap dropped key %q: %#v", key, out)
		}
	}
	for _, absent := range []string{"outgoing_base", "pending_local", "pending_outgoing", "pending_body", "pending_create", "body_sent"} {
		if _, ok := out[absent]; ok {
			t.Errorf("toMap emitted absent key %q: %#v", absent, out)
		}
	}
	wantSerializedLinks := [][]any{{"experiments", 7}, {"items", 9}}
	if !reflect.DeepEqual(out["links"], wantSerializedLinks) {
		t.Fatalf("serialized links = %#v, want %#v", out["links"], wantSerializedLinks)
	}
}

func TestSavedStateTransitions(t *testing.T) {
	created := newCreatedState(1)
	if !created.hasBase() || !created.PendingCreate || created.BodySent || created.baseContentType() != 1 {
		t.Fatalf("unexpected newCreatedState: %#v", created)
	}
	createdMap := created.toMap()
	if createdMap["body_sent"] != false || createdMap["pending_create"] != true {
		t.Fatalf("newCreatedState map = %#v", createdMap)
	}

	prov := created.provisionalState("<p>hi</p>", 1, []string{"secret.csv"})
	if !prov.canResume(RemoteBody("<p>hi</p>"), 1, "https://e.example") {
		t.Fatal("provisional state should be resumable for matching remote body")
	}

	prov.extra = map[string]any{"custom": "keep"}
	conflicted := prov.withConflict(RemoteBody(""), 1, "", "", []string{"secret.csv", "other.csv"})
	if conflicted.PendingCreate || conflicted.BodySent || conflicted.PendingBody != nil || conflicted.PendingBodyCT != 0 {
		t.Fatalf("withConflict must clear pending_create/body_sent/pending_body: %#v", conflicted)
	}
	if conflicted.PendingRemote == nil || *conflicted.PendingRemote != "" || conflicted.PendingRemoteCT != 1 {
		t.Fatalf("withConflict must preserve empty PendingRemote: %#v", conflicted)
	}
	if conflicted.extra["custom"] != "keep" {
		t.Fatalf("withConflict dropped extra key: %#v", conflicted.extra)
	}

	promoted := conflicted.promotePending("fallback", []string{"secret.csv", "other.csv"})
	if promoted == nil || promoted.RemoteBase == nil || *promoted.RemoteBase != "" {
		t.Fatalf("promotePending failed on empty pending_remote: %#v", promoted)
	}
	if promoted.LocalBase == nil || *promoted.LocalBase != "" {
		t.Fatalf("promotePending should use empty PendingLocal over fallback: %#v", promoted.LocalBase)
	}
	if promoted.OutgoingBase == nil || *promoted.OutgoingBase != "" {
		t.Fatalf("promotePending should preserve empty PendingOutgoing: %#v", promoted.OutgoingBase)
	}
	if promoted.PendingRemote != nil || promoted.PendingLocal != nil || promoted.PendingOutgoing != nil {
		t.Fatalf("promotePending must clear pending_* fields: %#v", promoted)
	}
	if promoted.ContentType != 1 || promoted.extra["custom"] != "keep" {
		t.Fatalf("promotePending lost content_type or extra: %#v", promoted)
	}
}
