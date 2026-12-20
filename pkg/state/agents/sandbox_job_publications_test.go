package agents_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDefinitionPublicationHistory(t *testing.T) {
	ctx := agents.WithSandboxJobPublisher(t.Context(), "account:"+account)
	pool := open(t)
	s := agents.New(pool)
	spec := func(cmd string) api.CreateSandboxJobRequest {
		return api.CreateSandboxJobRequest{Command: []string{cmd}}
	}
	page := func(before, limit int) api.SandboxJobDefinitionHistory {
		t.Helper()
		got, err := s.SandboxJobDefinitionHistory(ctx, account, "ci", api.SandboxJobDefinitionHistoryOptions{BeforeRevision: before, Limit: limit})
		if err != nil || got.Name != "ci" || got.Items == nil {
			t.Fatalf("page %+v %v", got, err)
		}
		return got
	}
	for _, before := range []int{0, 1} {
		if _, err := s.SandboxJobDefinitionHistory(ctx, account, "ci", api.SandboxJobDefinitionHistoryOptions{BeforeRevision: before}); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("unknown name: %v", err)
		}
	}
	// A revision published by an older binary has no attributable time,
	// actor or policy. The spec must never appear in the history.
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_job_definitions(account_id,name,revision,spec) VALUES ($1,'ci',1,'{"command":["private-old"]}')`, account); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if d, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec("private-active")); err != nil || d.Revision != 2 {
			t.Fatalf("save %+v %v", d, err)
		}
	}
	if _, err := s.SandboxJobDefinitionHistory(ctx, other, "ci", api.SandboxJobDefinitionHistoryOptions{}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign history: %v", err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, other, "ci", spec("foreign")); err != nil {
		t.Fatal(err)
	}
	ten, one := 10, 1
	policy := api.SandboxJobDefinitionProtection{RequireDraft: true, RequirePassingGate: true, MinRuns: &one, MaxRuntimeGrowthPercent: &ten}
	if err := s.SetSandboxJobDefinitionProtection(ctx, account, "ci", &policy); err != nil {
		t.Fatal(err)
	}
	protection, err := s.SandboxJobDefinitionProtection(ctx, account, "ci")
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"skipped", "private-candidate"} {
		if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", spec(cmd)); err != nil {
			t.Fatal(err)
		}
	}
	if len(page(0, 0).Items) != 2 {
		t.Fatal("drafts or duplicate saves appeared as publications")
	}
	if _, err := s.ActivateCheckedSandboxJobDefinition(ctx, account, "ci", 4, 2, protection.Version, nil); !errors.Is(err, agents.ErrSandboxJobDefinitionProtected) {
		t.Fatalf("missing gate %v", err)
	}
	observed := 2.0
	gate := &api.SandboxJobDefinitionGateResult{
		Mode: "fail", ComparisonMode: "strict", MinRuns: 1, ComparablePairs: 1, Outcome: "passed",
		Current:  api.SandboxJobRevisionSummary{Definition: api.SandboxJobDefinitionRef{Name: "ci", Revision: 4}},
		Baseline: &api.SandboxJobRevisionSummary{Definition: api.SandboxJobDefinitionRef{Name: "ci", Revision: 2}},
		Matching: &api.SandboxJobGateMatching{Pairs: []api.SandboxJobGatePair{{CurrentJobID: "trial", BaselineJobID: "base"}}},
		Checks:   []api.SandboxJobDefinitionGateCheck{{Metric: "median_command_ms", Limit: 5, Outcome: "passed", Observed: &observed}},
	}
	publisher := "key:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	activated, err := s.ActivateCheckedSandboxJobDefinition(agents.WithSandboxJobPublisher(ctx, publisher), account, "ci", 4, 2, protection.Version, gate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", api.SandboxJobDefinitionRollback{Revision: 2, ExpectedCurrentRevision: 4}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSandboxJobDefinitionProtection(ctx, account, "ci", nil); err != nil {
		t.Fatal(err)
	}
	first := page(0, 2)
	if len(first.Items) != 2 || first.NextBeforeRevision != 4 {
		t.Fatalf("first %+v", first)
	}
	rollback, promotion := first.Items[0], first.Items[1]
	if rollback.Method != "rollback" || rollback.Revision != 5 || rollback.PreviousActiveRevision != 4 || rollback.RestoredFromRevision != 2 || rollback.PublishedBy != "account:"+account || rollback.Gate != nil || !reflect.DeepEqual(rollback.Protection, &policy) {
		t.Fatalf("rollback %+v", rollback)
	}
	if promotion.Method != "promotion" || promotion.Revision != 4 || promotion.PreviousActiveRevision != 2 || promotion.PublishedBy != publisher || promotion.PublishedAt == nil || !promotion.PublishedAt.After(activated.CreatedAt) || !reflect.DeepEqual(promotion.Gate, gate) || !reflect.DeepEqual(promotion.Protection, &policy) {
		t.Fatalf("promotion %+v", promotion)
	}
	// A new publication must not shift the cursor or duplicate earlier items.
	if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", spec("new")); err != nil {
		t.Fatal(err)
	}
	second := page(first.NextBeforeRevision, 2)
	if len(second.Items) != 2 || second.NextBeforeRevision != 0 {
		t.Fatalf("second %+v", second)
	}
	saved, legacy := second.Items[0], second.Items[1]
	if saved.Method != "save" || saved.Revision != 2 || saved.PreviousActiveRevision != 1 || saved.PublishedBy != "account:"+account || saved.PublishedAt == nil || saved.Protection == nil || saved.Protection.RequireDraft || saved.Gate != nil {
		t.Fatalf("save %+v", saved)
	}
	if legacy.Method != "legacy" || legacy.Revision != 1 || legacy.PublishedAt != nil || legacy.PublishedBy != "" || legacy.Protection != nil || legacy.Gate != nil {
		t.Fatalf("legacy %+v", legacy)
	}
	if len(page(1, 0).Items) != 0 {
		t.Fatal("unexpected prior publication")
	}
	all := page(0, 0)
	data, err := json.Marshal(all)
	if err != nil || len(all.Items) != 5 || strings.Contains(string(data), "private-") || strings.Contains(string(data), "foreign") {
		t.Fatalf("history %s %v", data, err)
	}
}

func TestSandboxJobDefinitionPublicationAtomic(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	save := func(cmd string) api.CreateSandboxJobRequest {
		return api.CreateSandboxJobRequest{Command: []string{cmd}}
	}
	for _, cmd := range []string{"old", "active"} {
		if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", save(cmd)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PutSandboxJobDefinitionDraft(ctx, account, "ci", save("candidate")); err != nil {
		t.Fatal(err)
	}
	// Reject only the history insert, after the active plan has been written.
	if _, err := pool.Exec(ctx, `ALTER TABLE sandbox_job_definition_publications ADD CHECK (revision <= 2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutSandboxJobDefinition(ctx, account, "ci", save("changed")); err == nil {
		t.Fatal("save survived a failed history insert")
	}
	if _, err := s.RollbackSandboxJobDefinition(ctx, account, "ci", api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2}); err == nil {
		t.Fatal("rollback survived a failed history insert")
	}
	if _, err := s.ActivateSandboxJobDefinition(ctx, account, "ci", 3, 2); err == nil {
		t.Fatal("promotion survived a failed history insert")
	}
	if d, err := s.SandboxJobDefinition(ctx, account, "ci", 0); err != nil || d.Revision != 2 || d.LatestRevision != 3 {
		t.Fatalf("active %+v %v", d, err)
	}
	if d, err := s.SandboxJobDefinition(ctx, account, "ci", 3); err != nil || !d.Draft {
		t.Fatalf("lost draft %+v %v", d, err)
	}
}
