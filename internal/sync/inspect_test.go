package sync_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/sync"
	"github.com/youthesame/elport/internal/transclude"
)

const inspectBase = "https://elab.example.test"

func inspectFixture() *fakeAPI {
	figSum := sha256.Sum256([]byte("PNGDATA"))
	uploads := []any{
		map[string]any{"id": 11, "real_name": "fig.png", "long_name": "ab/fig-long.png", "storage": 1, "filesize": 7, "hash": hex.EncodeToString(figSum[:]), "hash_algorithm": "sha256"},
		map[string]any{"id": 12, "real_name": "data.csv", "long_name": "cd/data-long.csv", "storage": 1, "filesize": 4},
		map[string]any{"id": 13, "real_name": ".secret", "long_name": "ef/secret-long", "storage": 1},
	}
	body := "Intro ![fig](" + inspectBase + "/app/download.php?f=ab/fig-long.png&name=fig.png&storage=1)\n" +
		"Again ![fig2](" + inspectBase + "/app/download.php?f=ab/fig-long.png&name=fig.png&storage=1)\n" +
		"Gone ![x](" + inspectBase + "/app/download.php?f=zz/missing.png&name=missing.png&storage=1)\n"
	doc := map[string]any{
		"id": 5, "title": "Assay", "fullname": "Ada Lovelace", "date": "2026-11-23", "modified_at": "2026-11-24 09:00:00",
		"category_title": "Protocol", "status_title": "Running", "locked": 1, "content_type": 2,
		"tags_decoded": []any{map[string]any{"tag": "PCR"}, map[string]any{"tag": "1,2-dichloroethane"}},
		"body":         body,
		"uploads":      uploads,
		"steps": []any{
			map[string]any{"ordering": 2, "finished": 1, "body": "Second\n step"},
			map[string]any{"ordering": 1, "finished": 0, "body": "First step"},
			map[string]any{"ordering": 3, "finished": 0, "body": "   "},
		},
		"experiments_links":   []any{map[string]any{"entityid": 9, "title": "Related Exp"}},
		"related_items_links": []any{map[string]any{"entityid": 4, "title": "Buffer"}},
		"compounds_links": []any{map[string]any{
			"id": 1, "name": "Pd(PPh3)4", "molecular_formula": "C72H60P4Pd",
			"cas_number": "14221-01-3", "smiles": "c1ccc(cc1)P",
			"molecular_weight": "0.00", "userid": 7,
		}},
		"metadata": `{"elabftw":{"display_main_text":true},"extra_fields":{"Temp":{"type":"number","unit":"C","units":["C","K"],"value":"80","position":2},"Solvent":{"type":"select","value":["DMSO","","H2O"],"allow_multi_values":true,"position":1},"Done":{"type":"checkbox","value":"on","position":4},"Flag":{"type":"checkbox","value":true,"position":3},"TieB":{"type":"text","value":"b","position":2},"NoPosZ":{"type":"number","value":0,"unit":"mL"},"NoPosA":{"type":"text","value":"alpha"},"Empty":{"type":"text","value":""},"Blank":{"type":"text","value":"   "},"NilVal":{"type":"text","value":null},"Unchecked":{"type":"checkbox","value":false},"EmptySlice":{"type":"select","value":["","  "]}}}`,
		"comments": []any{
			map[string]any{"fullname": "Grace", "created_at": "2026-11-23 10:00", "modified_at": "2026-11-23 11:00", "comment": "Check gel", "email": "grace@example.test", "orcid": "0000-0001", "userid": 3},
		},
	}
	return &fakeAPI{
		entities:  map[string]map[string]any{entKey("experiments", 5): doc},
		uploads:   map[string][]map[string]any{entKey("experiments", 5): {uploads[0].(map[string]any), uploads[1].(map[string]any), uploads[2].(map[string]any)}},
		downloads: map[int][]byte{11: []byte("PNGDATA"), 12: []byte("a,b\n")},
	}
}

func TestViewOutputIsStable(t *testing.T) {
	var out, errBuf bytes.Buffer
	if err := sync.View(context.Background(), inspectFixture(), "experiments", 5, inspectBase, "", &out, &errBuf); err != nil {
		t.Fatal(err)
	}
	wantOut := "Intro ![fig](fig.png)\nAgain ![fig2](fig.png)\nGone ![x](" + inspectBase + "/app/download.php?f=zz/missing.png&name=missing.png&storage=1)\n"
	if out.String() != wantOut {
		t.Errorf("stdout = %q", out.String())
	}
	wantErr := "not shown in the body: 2 attachment(s) (.secret, data.csv), 1 compound(s), 3 step(s), 1 comment(s); see " + inspectBase + "/experiments.php?mode=view&id=5\n" +
		"links to experiments/9: Related Exp\n" +
		"linked from items/4: Buffer\n" +
		"step [ ] First step\n" +
		"step [x] Second step\n" +
		"warning: attachment not found among this entity's uploads, kept as a URL (not downloaded, not localized): missing.png\n" +
		"1 attachment(s) shown by file name; -o DIR writes them beside the body\n"
	if errBuf.String() != wantErr {
		t.Errorf("stderr = %q", errBuf.String())
	}
}

func TestInspectBuildsReadableEntity(t *testing.T) {
	api := inspectFixture()
	remote := &sync.Remote{API: api, Entity: "experiments", ID: 5, BaseURL: inspectBase}
	doc, _ := remote.Get(context.Background())
	r, err := sync.Inspect(context.Background(), remote, doc)
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "Assay" || r.Author != "Ada Lovelace" || r.Date != "2026-11-23" || r.ModifiedAt != "2026-11-24 09:00:00" ||
		r.Category != "Protocol" || r.Status != "Running" || !r.Locked || r.IsHTML || r.URL != inspectBase+"/experiments.php?mode=view&id=5" {
		t.Fatalf("metadata: %+v", r)
	}
	if strings.Join(r.Tags, "|") != "PCR|1,2-dichloroethane" {
		t.Fatalf("tags: %v", r.Tags)
	}
	if !strings.HasPrefix(r.Body, "Intro ![fig](fig.png)") {
		t.Fatalf("body: %q", r.Body)
	}
	if len(r.Steps) != 2 || r.Steps[0].Body != "First step" || r.Steps[0].Finished || r.Steps[1].Body != "Second step" || !r.Steps[1].Finished {
		t.Fatalf("steps: %+v", r.Steps)
	}
	if len(r.Links) != 2 ||
		r.Links[0] != (sync.EntityLink{Direction: "links to", Entity: "experiments", ID: "9", URL: inspectBase + "/experiments.php?mode=view&id=9", Title: "Related Exp"}) ||
		r.Links[1] != (sync.EntityLink{Direction: "linked from", Entity: "items", ID: "4", URL: inspectBase + "/database.php?mode=view&id=4", Title: "Buffer"}) {
		t.Fatalf("links: %+v", r.Links)
	}
	wantExtra := []sync.ExtraField{
		{Label: "Solvent", Value: "DMSO, H2O"},
		{Label: "Temp", Value: "80 C"},
		{Label: "TieB", Value: "b"},
		{Label: "Flag", Value: "true"},
		{Label: "Done", Value: "on"},
		{Label: "NoPosA", Value: "alpha"},
		{Label: "NoPosZ", Value: "0 mL"},
	}
	if len(r.ExtraFields) != len(wantExtra) {
		t.Fatalf("extra fields len=%d: %+v", len(r.ExtraFields), r.ExtraFields)
	}
	for i := range wantExtra {
		if r.ExtraFields[i] != wantExtra[i] {
			t.Fatalf("extra field[%d] = %+v, want %+v", i, r.ExtraFields[i], wantExtra[i])
		}
	}
	wantCompounds := []sync.EntityCompound{
		{ID: "1", Name: "Pd(PPh3)4", Formula: "C72H60P4Pd", CAS: "14221-01-3", SMILES: "c1ccc(cc1)P"},
	}
	if len(r.Compounds) != 1 || r.Compounds[0] != wantCompounds[0] {
		t.Fatalf("compounds: %+v", r.Compounds)
	}
	if len(r.Comments) != 1 || r.Comments[0] != (sync.EntityComment{Fullname: "Grace", CreatedAt: "2026-11-23 10:00", ModifiedAt: "2026-11-23 11:00", Text: "Check gel"}) {
		t.Fatalf("comments: %+v", r.Comments)
	}
	if len(r.Used) != 1 || r.Used[0].ID != 11 {
		t.Fatalf("used: %+v", r.Used)
	}
	names := []string{}
	for _, u := range r.Attachments {
		names = append(names, transclude.UploadName(u))
	}
	if strings.Join(names, ",") != "fig.png,data.csv" {
		t.Fatalf("attachments: %v", names)
	}
	if len(r.Unmatched) != 1 || r.Unmatched[0] != "missing.png" {
		t.Fatalf("unmatched: %v", r.Unmatched)
	}

	doc["metadata"] = "{not valid json"
	r2, err := sync.Inspect(context.Background(), remote, doc)
	if err != nil || len(r2.ExtraFields) != 0 {
		t.Fatalf("invalid metadata JSON must be ignored cleanly: %+v %v", r2, err)
	}
}

func TestViewAttachmentByID(t *testing.T) {
	api := inspectFixture()
	var out bytes.Buffer
	if err := sync.ViewAttachmentByID(context.Background(), api, "experiments", 5, 11, &out); err != nil || out.String() != "PNGDATA" {
		t.Fatalf("by id: %q %v", out.String(), err)
	}
	out.Reset()
	if err := sync.ViewAttachmentByID(context.Background(), api, "experiments", 5, 13, &out); err == nil || out.Len() != 0 {
		t.Fatalf("hidden attachment must be refused: %v", err)
	}
	if err := sync.ViewAttachmentByID(context.Background(), api, "experiments", 5, 99, &out); err == nil || !strings.Contains(err.Error(), "#11 fig.png") {
		t.Fatalf("missing id should list available attachments: %v", err)
	}
	api.downloads[11] = []byte("TAMPERED")
	if err := sync.ViewAttachmentByID(context.Background(), api, "experiments", 5, 11, &out); err == nil || !strings.Contains(err.Error(), "SHA-256") || out.Len() != 0 {
		t.Fatalf("SHA-256 mismatch must fail without writing: %v", err)
	}
}
