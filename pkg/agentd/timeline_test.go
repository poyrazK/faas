package agentd_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261222121500 — a run's timeline shows its states, its boot and how
// much it wrote, never what it wrote.
func TestRunTimeline(t *testing.T) {
	pool, store := openStore(t)
	id := queueRun(t, store, "ok")
	a := newAgentd(t, store, &fakeSchedd{})
	if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	page, err := store.RunEvents(context.Background(), account, id, 0, 100)
	if err != nil || !page.Finished {
		t.Fatalf("timeline %+v %v", page, err)
	}
	var types []string
	for _, e := range page.Items {
		types = append(types, e.Type)
		if e.Type != api.AgentRunEventOutput {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(e.Data, &data); err != nil || len(data) != 1 ||
			data["bytes"] != float64(len("working on Triage PR 7: be brief")) {
			t.Errorf("output event %s %v", e.Data, err)
		}
	}
	if want := []string{"state", "state", "state", "boot", "output", "state"}; !slices.Equal(types, want) {
		t.Fatalf("events %v, want %v", types, want)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE agent_run_timelines SET finished_at=now()-interval '1 year'`); err != nil {
		t.Fatal(err)
	}
	if err := a.PruneOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if page, err := store.RunEvents(context.Background(), account, id, 0, 100); err != nil || len(page.Items) != 0 {
		t.Fatalf("pruning kept an expired timeline: %+v %v", page, err)
	}
}

// adr: 20261222121500 amendment 1 — a version that records content keeps the
// text its run printed. A line still being written waits, so a key split over
// two chunks is replaced, and no byte is counted twice.
func TestRunTimelineRecordsOutputText(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	id := queueRun(t, store, "leaky")
	if _, err := pool.Exec(ctx, `UPDATE agent_versions SET record_content=true`); err != nil {
		t.Fatal(err)
	}
	if claimed, err := newAgentd(t, store, &fakeSchedd{}).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	page, err := store.RunEvents(ctx, account, id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var counted int
	for _, e := range page.Items {
		if e.Type != api.AgentRunEventOutput {
			continue
		}
		var data struct {
			Bytes int `json:"bytes"`
		}
		content, err := store.RunEventContent(ctx, account, id, e.Seq)
		if err != nil || !e.HasContent || content.Output == nil || json.Unmarshal(e.Data, &data) != nil {
			t.Fatalf("output event %+v %v", e, err)
		}
		text += *content.Output
		counted += data.Bytes
	}
	first := "working on Triage PR 7: be brief\n"
	if want := first + "key [REDACTED:aws_access_key] found\nbye"; text != want {
		t.Errorf("recorded %q, want %q", text, want)
	}
	if want := len(first) + len("key AKIAQQQQQQQQQQQQQQQQ found\nbye"); counted != want {
		t.Errorf("counted %d bytes, want %d", counted, want)
	}
}
