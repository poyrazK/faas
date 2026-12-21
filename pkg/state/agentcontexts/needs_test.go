package agentcontexts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func TestNeedsSearchFirstGroupAnswerDismiss(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "support", map[string]string{
		"knowledge/refunds.md": "# Refunds\n\nRefund policy: 30 days from purchase.\n",
	}), "", false); err != nil {
		t.Fatal(err)
	}
	res, err := s.Resolve(ctx, acct, "support", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRead(ctx, acct, "run-a", agentcontexts.ReadEvent{Kind: api.AgentContextEventIndex, Resolution: res}); err != nil {
		t.Fatal(err)
	}

	// The resolution answers a topic whose every word is in one file.
	got, err := s.RecordNeed(ctx, acct, "run-a", "", api.AgentContextNeedRequest{Topic: "Refund policy", Question: "How long do refunds take?"})
	if err != nil || got.Status != api.AgentContextNeedAnsweredBySearch || len(got.Hits) == 0 || got.Hits[0].Path != "knowledge/refunds.md" ||
		got.ResolutionID != res.ID || got.TopicKey != "refund policy" {
		t.Fatalf("searched need = %+v, %v", got, err)
	}
	// It does not answer a topic it lacks; that need stays open.
	for i, run := range []string{"run-a", "run-b", "run-b"} {
		got, err = s.RecordNeed(ctx, acct, run, "", api.AgentContextNeedRequest{Topic: []string{"Shipping times", "shipping-TIMES", "Shipping  times!"}[i],
			Question: "Where do you ship?", Reason: "customer asked"})
		if err != nil || got.Status != api.AgentContextNeedOpen {
			t.Fatalf("open need %d = %+v, %v", i, got, err)
		}
	}
	// A run without a resolution still records an open need.
	if got, err = s.RecordNeed(ctx, acct, "run-c", "", api.AgentContextNeedRequest{Topic: "Warranty", Question: "Is there one?"}); err != nil ||
		got.Status != api.AgentContextNeedOpen || got.ResolutionID != "" {
		t.Fatalf("unresolved need = %+v, %v", got, err)
	}
	// The run's timeline shows the need.
	detail, err := s.RunDetail(ctx, acct, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	needs := 0
	for _, ev := range detail.Events {
		if ev.Kind == api.AgentContextEventNeed {
			needs++
		}
	}
	if needs != 2 {
		t.Fatalf("need events on run-a = %d; events %+v", needs, detail.Events)
	}

	groups, err := s.ListNeeds(ctx, acct, "")
	if err != nil || len(groups) != 2 || groups[0].TopicKey != "shipping times" || groups[0].Count != 3 || groups[0].Runs != 2 ||
		len(groups[0].Questions) != 3 {
		t.Fatalf("open groups = %+v, %v", groups, err)
	}
	if all, _ := s.ListNeeds(ctx, acct, "all"); len(all) != 3 {
		t.Fatalf("all groups = %+v", all)
	}
	if others, _ := s.ListNeeds(ctx, other, ""); len(others) != 0 {
		t.Fatalf("another account sees needs: %+v", others)
	}

	// Answering puts the answer in a draft version and closes the topic.
	ans, err := s.AnswerNeeds(ctx, acct, api.PlanPro, api.AgentContextNeedAnswerRequest{Topic: "SHIPPING times", Context: "support",
		Path: "knowledge/shipping.md", Answer: "We ship to the US and Canada."})
	if err != nil || ans.Answered != 3 || ans.Version.Version != 2 || ans.Version.Live {
		t.Fatalf("answer = %+v, %v", ans, err)
	}
	pkg, _ := s.Get(ctx, acct, "support")
	if pkg.LiveVersion == nil || *pkg.LiveVersion != 1 {
		t.Fatalf("answering moved live: %+v", pkg)
	}
	draftRes, err := s.Resolve(ctx, acct, "support", 2)
	if err != nil {
		t.Fatal(err)
	}
	_, body, err := s.ReadFile(ctx, acct, draftRes, "knowledge/shipping.md")
	if err != nil || string(body) != "## Shipping times!\n\nWe ship to the US and Canada.\n" {
		t.Fatalf("shipping.md = %q, %v", body, err)
	}
	if _, body, _ := s.ReadFile(ctx, acct, draftRes, "knowledge/refunds.md"); !strings.Contains(string(body), "30 days") {
		t.Fatalf("draft lost refunds.md: %q", body)
	}
	answered, _ := s.ListNeeds(ctx, acct, api.AgentContextNeedAnswered)
	if len(answered) != 1 || answered[0].Context != "support@2" || answered[0].Path != "knowledge/shipping.md" {
		t.Fatalf("answered groups = %+v", answered)
	}
	if _, err := s.AnswerNeeds(ctx, acct, api.PlanPro, api.AgentContextNeedAnswerRequest{Topic: "shipping times", Context: "support",
		Path: "knowledge/shipping.md", Answer: "again"}); !errors.Is(err, agentcontexts.ErrNoOpenNeeds) {
		t.Fatalf("answering a closed topic = %v", err)
	}
	if _, err := s.AnswerNeeds(ctx, acct, api.PlanPro, api.AgentContextNeedAnswerRequest{Topic: "warranty", Context: "nope",
		Path: "a.md", Answer: "x"}); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("answering into a missing package = %v", err)
	}
	if _, err := s.AnswerNeeds(ctx, acct, api.PlanPro, api.AgentContextNeedAnswerRequest{Topic: "warranty", Context: "support",
		Path: "../a.md", Answer: "x"}); err == nil {
		t.Fatal("an unclean answer path was accepted")
	}

	if n, err := s.DismissNeeds(ctx, acct, "warranty"); err != nil || n != 1 {
		t.Fatalf("dismiss = %d, %v", n, err)
	}
	if _, err := s.DismissNeeds(ctx, acct, "warranty"); !errors.Is(err, agentcontexts.ErrNoOpenNeeds) {
		t.Fatalf("second dismiss = %v", err)
	}

	// Validation and caps.
	for _, req := range []api.AgentContextNeedRequest{{Topic: "", Question: "q"}, {Topic: "!!", Question: "q"},
		{Topic: "t", Question: ""}, {Topic: strings.Repeat("t", 121), Question: "q"}} {
		if _, err := s.RecordNeed(ctx, acct, "run-a", "", req); err == nil {
			t.Fatalf("need %+v was accepted", req)
		}
	}
	if _, err := s.RecordNeed(ctx, acct, "bad key!", "", api.AgentContextNeedRequest{Topic: "t", Question: "q"}); !errors.Is(err, agentcontexts.ErrInvalidRun) {
		t.Fatalf("bad run key = %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_needs (account_id, run_key, topic, topic_key, question, status)
		SELECT $1, 'run-full', 't', 't', 'q', 'answered' FROM generate_series(1, $2)`, acct, api.AgentContextNeedsPerRunMax); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordNeed(ctx, acct, "run-full", "", api.AgentContextNeedRequest{Topic: "t", Question: "q"}); !errors.Is(err, agentcontexts.ErrNeedsLimit) {
		t.Fatalf("need past the run cap = %v", err)
	}

	// Retention.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_needs SET created_at = now() - interval '91 days' WHERE run_key = 'run-full'`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepNeeds(ctx, time.Now(), 1000); err != nil || n != int64(api.AgentContextNeedsPerRunMax) {
		t.Fatalf("sweep = %d, %v", n, err)
	}
}

func TestProposalsManual(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{"instructions/ui.md": "Use Dialog.\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	res, _ := s.Resolve(ctx, acct, "frontend", 0)
	if err := s.RecordRead(ctx, acct, "run-1", agentcontexts.ReadEvent{Kind: api.AgentContextEventIndex, Resolution: res}); err != nil {
		t.Fatal(err)
	}

	p, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Run: "run-1", Correction: "Never use alert()."})
	if err != nil || p.Status != api.AgentContextProposalReady || p.Version == nil || *p.Version != 2 || p.BaseVersion != 1 ||
		p.Path != api.AgentContextCorrectionsPath {
		t.Fatalf("proposal = %+v, %v", p, err)
	}
	draft, _ := s.Resolve(ctx, acct, "frontend", 2)
	if _, body, err := s.ReadFile(ctx, acct, draft, api.AgentContextCorrectionsPath); err != nil ||
		string(body) != "## Correction from run run-1\n\nNever use alert().\n" {
		t.Fatalf("corrections.md = %q, %v", body, err)
	}
	got, err := s.Proposal(ctx, acct, "frontend", p.ID)
	if err != nil || got.BaseRuns != 1 || len(got.BaseRunKeys) != 1 || got.BaseRunKeys[0] != "run-1" {
		t.Fatalf("proposal detail = %+v, %v", got, err)
	}
	// A second proposal appends to the named file of the live version.
	p2, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Correction: "Prefer toasts.", Path: "instructions/ui.md"})
	if err != nil || *p2.Version != 3 {
		t.Fatalf("second proposal = %+v, %v", p2, err)
	}
	d3, _ := s.Resolve(ctx, acct, "frontend", 3)
	if _, body, _ := s.ReadFile(ctx, acct, d3, "instructions/ui.md"); string(body) != "Use Dialog.\n\n## Correction\n\nPrefer toasts.\n" {
		t.Fatalf("ui.md = %q", body)
	}
	if list, err := s.ListProposals(ctx, acct, "frontend"); err != nil || len(list) != 2 || list[0].ID != p2.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}

	if promoted, err := s.PromoteProposal(ctx, acct, "frontend", p.ID); err != nil || promoted.Status != api.AgentContextProposalPromoted {
		t.Fatalf("promote = %+v, %v", promoted, err)
	}
	if pkg, _ := s.Get(ctx, acct, "frontend"); *pkg.LiveVersion != 2 {
		t.Fatalf("live = %v", *pkg.LiveVersion)
	}
	// adr: 20261218233807 §8 — p2 was drafted from v1; promoting it now
	// would drop p's correction, so it is refused and live stays at v2.
	if _, err := s.PromoteProposal(ctx, acct, "frontend", p2.ID); !errors.Is(err, agentcontexts.ErrProposalStale) {
		t.Fatalf("promoting a stale proposal = %v", err)
	}
	if pkg, _ := s.Get(ctx, acct, "frontend"); *pkg.LiveVersion != 2 {
		t.Fatalf("live after a stale promote = %v", *pkg.LiveVersion)
	}
	if _, err := s.DiscardProposal(ctx, acct, "frontend", p.ID); !errors.Is(err, agentcontexts.ErrProposalState) {
		t.Fatalf("discarding a promoted proposal = %v", err)
	}
	if d, err := s.DiscardProposal(ctx, acct, "frontend", p2.ID); err != nil || d.Status != api.AgentContextProposalDiscarded {
		t.Fatalf("discard = %+v, %v", d, err)
	}
	if _, err := s.PromoteProposal(ctx, acct, "frontend", p2.ID); !errors.Is(err, agentcontexts.ErrProposalState) {
		t.Fatalf("promoting a discarded proposal = %v", err)
	}
	if _, err := s.Proposal(ctx, other, "frontend", p.ID); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("another account read a proposal: %v", err)
	}

	// draft_with must name an AI integration of the account.
	const aiInt, plain = "bbbbbbbb-0000-0000-0000-000000000001", "bbbbbbbb-0000-0000-0000-000000000002"
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai'), ($3, $2, 'stripe', NULL)`,
		aiInt, acct, plain); err != nil {
		t.Fatal(err)
	}
	for _, with := range []string{plain, "not-a-uuid", "bbbbbbbb-0000-0000-0000-000000000009"} {
		if _, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Correction: "x", DraftWith: with, Model: "gpt-4o"}); !errors.Is(err, agentcontexts.ErrDraftWithUnavailable) {
			t.Fatalf("draft_with %s = %v", with, err)
		}
	}
	drafting, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Correction: "Say confirm() too.", DraftWith: aiInt, Model: "gpt-4o"})
	if err != nil || drafting.Status != api.AgentContextProposalDrafting || drafting.Version != nil || drafting.DraftWith != aiInt {
		t.Fatalf("drafting proposal = %+v, %v", drafting, err)
	}
	if _, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Correction: "x", DraftWith: aiInt}); err == nil {
		t.Fatal("draft_with without a model was accepted")
	}
	if _, err := s.Propose(ctx, acct, api.PlanPro, "nope", api.AgentContextProposalRequest{Correction: "x"}); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("proposal for a missing package = %v", err)
	}
}

func TestMaterializeDrafts(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{"instructions/ui.md": "Use Dialog.\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	const aiInt = "bbbbbbbb-0000-0000-0000-000000000001"
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai')`, aiInt, acct); err != nil {
		t.Fatal(err)
	}
	propose := func(diff string) string {
		t.Helper()
		p, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Correction: "Never alert().", DraftWith: aiInt, Model: "gpt-4o"})
		if err != nil {
			t.Fatal(err)
		}
		// outboundd's FinishAgentContextDraft.
		if _, err := pool.Exec(ctx, `UPDATE agent_context_proposals SET status = 'drafted', draft_diff = $2 WHERE id = $1`, p.ID, diff); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	good := propose("```diff\n--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1,2 @@\n Use Dialog.\n+Never use alert().\n```")
	bad := propose("--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1 @@\n-Not in the file\n+x\n")
	discarded := propose("--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1 @@\n-Use Dialog.\n+y\n")
	if _, err := s.DiscardProposal(ctx, acct, "frontend", discarded); err != nil {
		t.Fatal(err)
	}
	// A drafted proposal reads as drafting until its version exists.
	if p, _ := s.Proposal(ctx, acct, "frontend", good); p.Status != api.AgentContextProposalDrafting {
		t.Fatalf("drafted proposal status = %s", p.Status)
	}
	if n, err := s.MaterializeDrafts(ctx, 10); err != nil || n != 2 {
		t.Fatalf("materialize = %d, %v", n, err)
	}
	p, _ := s.Proposal(ctx, acct, "frontend", good)
	if p.Status != api.AgentContextProposalReady || p.Version == nil || *p.Version != 2 {
		t.Fatalf("good proposal = %+v", p)
	}
	res, _ := s.Resolve(ctx, acct, "frontend", 2)
	if _, body, _ := s.ReadFile(ctx, acct, res, "instructions/ui.md"); string(body) != "Use Dialog.\nNever use alert().\n" {
		t.Fatalf("drafted ui.md = %q", body)
	}
	if pkg, _ := s.Get(ctx, acct, "frontend"); *pkg.LiveVersion != 1 {
		t.Fatalf("a draft went live: %+v", pkg)
	}
	if p, _ := s.Proposal(ctx, acct, "frontend", bad); p.Status != api.AgentContextProposalFailed || p.ErrorCode != "agent_context_diff_invalid" {
		t.Fatalf("bad proposal = %+v", p)
	}
	if p, _ := s.Proposal(ctx, acct, "frontend", discarded); p.Status != api.AgentContextProposalDiscarded {
		t.Fatalf("discarded proposal = %+v", p)
	}
	if n, err := s.MaterializeDrafts(ctx, 10); err != nil || n != 0 {
		t.Fatalf("second pass = %d, %v", n, err)
	}
}
