package browse_test

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/youthesame/elport/internal/browse"
)

type fakeSearcher struct {
	pages  [][]map[string]any
	calls  []url.Values
	entity string
}

func (f *fakeSearcher) Search(_ context.Context, entity string, params url.Values) ([]map[string]any, error) {
	f.entity = entity
	f.calls = append(f.calls, params)
	idx := len(f.calls) - 1
	if idx >= len(f.pages) {
		return nil, nil
	}
	return f.pages[idx], nil
}

func TestEntitiesTableJSONTruncationAndPagination(t *testing.T) {
	limit := 2
	fs := &fakeSearcher{
		pages: [][]map[string]any{
			{
				{"id": 9, "date": "2026-11-20", "modified_at": "2026-11-22 10:00", "fullname": "Ada Lovelace", "title": "First"},
				{"id": 120, "date": "2026-11-21", "modified_at": "2026-11-23 12:00", "title": "Second"},
			},
		},
	}
	var out, errBuf bytes.Buffer
	err := browse.Entities(context.Background(), fs, browse.ListOptions{
		Entity: "experiments",
		Scope:  "team",
		Limit:  &limit,
		Order:  "lastchange",
		Tags:   []string{"a,b", "c"},
	}, &out, &errBuf)
	if err != nil {
		t.Fatalf("Entities: %v", err)
	}
	wantOut := "9    2026-11-22 10:00  Ada Lovelace  First\n120  2026-11-23 12:00  -             Second\n"
	if out.String() != wantOut {
		t.Errorf("stdout =\n%q\nwant:\n%q", out.String(), wantOut)
	}
	if !strings.Contains(errBuf.String(), "showing 2; raise --limit") {
		t.Errorf("expected truncation notice on stderr, got %q", errBuf.String())
	}
	if gotTags := fs.calls[0]["tags[]"]; len(gotTags) != 2 || gotTags[0] != "a,b" || gotTags[1] != "c" {
		t.Errorf("tags[] params = %v, want [a,b c]", gotTags)
	}

	paged := &fakeSearcher{
		pages: [][]map[string]any{
			{{"id": 1, "title": "A"}, {"id": 2, "title": "B"}},
			{{"id": 3, "title": "C"}},
			{},
		},
	}
	out.Reset()
	errBuf.Reset()
	err = browse.Entities(context.Background(), paged, browse.ListOptions{
		Entity: "items",
		Scope:  "self",
		Limit:  nil,
		AsJSON: true,
	}, &out, &errBuf)
	if err != nil {
		t.Fatalf("Entities --all --json: %v", err)
	}
	if len(paged.calls) != 3 || paged.calls[1].Get("offset") != "2" || paged.calls[2].Get("offset") != "3" {
		t.Fatalf("unexpected paging calls: %+v", paged.calls)
	}
	if !strings.Contains(out.String(), `"title": "C"`) || errBuf.Len() != 0 {
		t.Errorf("unexpected --all --json output: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}

func TestEntitiesValidationErrors(t *testing.T) {
	zero := 0
	fs := &fakeSearcher{}
	var out, errBuf bytes.Buffer
	if err := browse.Entities(context.Background(), fs, browse.ListOptions{Entity: "experiments", Scope: "self", Limit: &zero}, &out, &errBuf); err == nil {
		t.Error("expected error for limit=0")
	}
	if err := browse.Entities(context.Background(), fs, browse.ListOptions{Entity: "experiments", Scope: "self", Offset: -1}, &out, &errBuf); err == nil {
		t.Error("expected error for offset=-1")
	}
}

func TestActivityHeatmapMatchesFormat(t *testing.T) {
	today := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	rows := []map[string]any{
		{"created_at": "2026-11-23 09:00:00", "userid": 1, "fullname": "Ada Lovelace"},
		{"created_at": "2026-11-23 11:00:00", "userid": 1, "fullname": "Ada Lovelace"},
		{"created_at": "2026-11-20 15:00:00", "userid": 1, "fullname": "Ada Lovelace"},
	}
	out := browse.Activity(rows, "experiments", today, false, 20)
	for _, want := range []string{
		"experiments created per day · ",
		"Ada Lovelace  3 experiments · 2 active days",
		"Mon ",
		"· 0  ░ 1  ▒ 2  ▓ 3  █ 4+",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Activity output missing %q:\n%s", want, out)
		}
	}

	empty := browse.Activity(nil, "experiments", today, false, 20)
	if !strings.HasPrefix(empty, "no experiments created since ") {
		t.Errorf("empty Activity = %q", empty)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, context.Canceled
}

func TestEntitiesPropagatesStdoutWriteError(t *testing.T) {
	limit := 10
	fs := &fakeSearcher{
		pages: [][]map[string]any{{{"id": 1, "date": "2026-11-23", "title": "A"}}},
	}
	var errBuf bytes.Buffer
	if err := browse.Entities(context.Background(), fs, browse.ListOptions{
		Entity: "experiments",
		Scope:  "self",
		Limit:  &limit,
	}, failingWriter{}, &errBuf); err == nil {
		t.Fatal("expected stdout write error to propagate")
	}
}

func TestEntitiesAuthorColumnByScope(t *testing.T) {
	rows := []map[string]any{
		{"id": 7, "date": "2026-11-20", "fullname": "Ada Lovelace", "title": "First"},
		{"id": 12, "date": "2026-11-21", "fullname": "   ", "title": ""},
		{"id": 45, "date": "2026-11-22", "fullname": "松井 太郎", "title": "Japanese"},
		{"id": 100, "date": "2026-11-23", "fullname": "Bob", "title": "Fourth"},
	}

	cases := []struct {
		scope string
		want  string
	}{
		{
			scope: "self",
			want:  "7    2026-11-20  First\n12   2026-11-21\n45   2026-11-22  Japanese\n100  2026-11-23  Fourth\n",
		},
		{
			scope: "team",
			want:  "7    2026-11-20  Ada Lovelace  First\n12   2026-11-21  -\n45   2026-11-22  松井 太郎     Japanese\n100  2026-11-23  Bob           Fourth\n",
		},
		{
			scope: "all",
			want:  "7    2026-11-20  Ada Lovelace  First\n12   2026-11-21  -\n45   2026-11-22  松井 太郎     Japanese\n100  2026-11-23  Bob           Fourth\n",
		},
	}

	limit := 50
	for _, tc := range cases {
		fs := &fakeSearcher{pages: [][]map[string]any{rows}}
		var out, errBuf bytes.Buffer
		err := browse.Entities(context.Background(), fs, browse.ListOptions{
			Entity: "experiments",
			Scope:  tc.scope,
			Limit:  &limit,
		}, &out, &errBuf)
		if err != nil {
			t.Fatalf("scope=%s: %v", tc.scope, err)
		}
		if out.String() != tc.want {
			t.Errorf("scope=%s stdout =\n%q\nwant:\n%q", tc.scope, out.String(), tc.want)
		}
	}
}
