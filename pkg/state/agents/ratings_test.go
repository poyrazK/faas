package agents_test

// adr: 20261228160000: a customer's rating is one score of its own finished
// run, and only charged customers count in public, once each.

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCustomersRateRuns(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	spec := startable(500)
	if _, _, err := s.PutOffer(ctx, account, "triage", spec, 5); err != nil {
		t.Fatal(err)
	}
	run := func(tenantID, key string) string {
		t.Helper()
		r, _, err := start(s, tenantID, key)
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	rate := func(tenantID, runID string, positive bool, comment string) error {
		_, err := s.RateRun(ctx, account, tenantID, runID, agents.Rating{Positive: positive, Comment: comment})
		return err
	}
	first, second, other := run(tenant, "one"), run(tenant, "two"), run(neighbor, "one")
	if err := rate(tenant, first, true, ""); !errors.Is(err, agents.ErrRunNotFinished) {
		t.Fatalf("rated a run that is not over: %v", err)
	}
	exec(`UPDATE agent_runs SET state = 'succeeded', started_at = now(), finished_at = now() WHERE id = ANY($1::uuid[])`, []string{first, second, other})
	if err := rate(neighbor, first, false, ""); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("rated another customer's run: %v", err)
	}
	for _, step := range []struct {
		tenant, run string
		positive    bool
		comment     string
	}{{tenant, first, false, "wrong file"}, {tenant, first, true, "better"}, {tenant, second, false, "slow"}, {neighbor, other, true, ""}} {
		if err := rate(step.tenant, step.run, step.positive, step.comment); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := s.RunRating(ctx, account, tenant, first); err != nil || r == nil || !r.Positive || r.Comment != "better" {
		t.Fatalf("a second rating replaces the first: %+v, %v", r, err)
	}
	if r, err := s.RunRating(ctx, account, neighbor, first); err != nil || r != nil {
		t.Fatalf("another customer reads the rating: %+v, %v", r, err)
	}

	summary := func() agents.RatingSummary {
		t.Helper()
		all, err := s.RatingSummaries(ctx, account, "")
		if err != nil {
			t.Fatal(err)
		}
		one, err := s.RatingSummaries(ctx, account, "triage")
		if err != nil || one["triage"] != all["triage"] {
			t.Fatalf("one agent %+v, all %+v, %v", one, all, err)
		}
		return all["triage"]
	}
	if got := summary(); got != (agents.RatingSummary{}) {
		t.Fatalf("customers nobody charged count: %+v", got)
	}
	charge := `INSERT INTO agent_run_charges (run_id, account_id, tenant_id, agent_id, offer_revision, pricing_model, amount_millicents, reason, finished_at)
		SELECT id, account_id, tenant_id, agent_id, offer_revision, 'per_run', $2, $3, now() FROM agent_runs WHERE id = $1`
	exec(charge, first, 500, "succeeded")
	exec(charge, other, 0, "trial")
	// The newest rating of the one charged customer is its vote.
	if got := summary(); got != (agents.RatingSummary{Customers: 1}) {
		t.Fatalf("summary = %+v", got)
	}
	exec(`INSERT INTO agent_run_charge_waivers (run_id, account_id, reason) VALUES ($1, $2, 'sorry')`, first, account)
	if got := summary(); got.Customers != 1 {
		t.Fatalf("a waiver removed the rating: %+v", got)
	}

	// The seller sees every rating and can delete none.
	list, err := s.AgentRatings(ctx, account, "triage", 10)
	if err != nil || len(list) != 3 {
		t.Fatalf("ratings %+v, %v", list, err)
	}
	if err := s.DeleteScore(ctx, account, second, api.AgentRatingScoreName, nil); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("the seller deleted a rating: %v", err)
	}
	if err := s.RemoveRating(ctx, account, neighbor, second); err != nil {
		t.Fatal(err)
	}
	if r, err := s.RunRating(ctx, account, tenant, second); err != nil || r == nil {
		t.Fatalf("another customer removed the rating: %+v, %v", r, err)
	}
	if err := s.RemoveRating(ctx, account, tenant, second); err != nil {
		t.Fatal(err)
	}
	if got := summary(); got != (agents.RatingSummary{Customers: 1, Positive: 1}) {
		t.Fatalf("after taking the bad one back: %+v", got)
	}
	// A new agent with a deleted one's name starts without its ratings.
	exec(`UPDATE agents SET state = 'deleted', deleted_at = now() WHERE account_id = $1 AND name = 'triage'`, account)
	if got := summary(); got.Customers != 0 {
		t.Fatalf("a deleted agent's ratings count: %+v", got)
	}
	if list, err := s.AgentRatings(ctx, account, "triage", 10); err != nil || len(list) != 0 {
		t.Fatalf("a deleted agent's ratings are listed: %+v, %v", list, err)
	}
	exec(`UPDATE agents SET state = 'active', deleted_at = NULL WHERE account_id = $1 AND name = 'triage'`, account)
	if got := summary(); got.Customers != 1 {
		t.Fatalf("the active agent's rating is gone: %+v", got)
	}
	exec(`UPDATE agent_run_scores SET updated_at = now() - make_interval(days => $1)`, api.AgentRatingWindowDays+1)
	if got := summary(); got.Customers != 0 {
		t.Fatalf("an old rating counts: %+v", got)
	}
}
