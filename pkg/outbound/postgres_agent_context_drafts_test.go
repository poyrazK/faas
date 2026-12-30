package outbound_test

// adr: 20261218233807 — outboundd claims a draft_with proposal with its base
// version's files, one worker at a time, and stores the diff for apid.

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func TestPostgresAgentContextDraftClaim(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("ctx-draft-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "drafter",
		Origin: "https://api.example.com", AllowedMethods: []string{http.MethodPost},
		AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: outbound.IntegrationOwnerCustomer,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 100, Burst: 20, MaxInFlight: 20, RequestTimeoutMS: 30_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, offer.ID, state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI}); err != nil {
		t.Fatal(err)
	}
	contexts := agentcontexts.New(pool)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for path, body := range map[string]string{"instructions/ui.md": "Use Dialog.\n", "knowledge/a.md": "A\n"} {
		_ = tw.WriteHeader(&tar.Header{Name: path, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	b, err := agentcontext.ReadArchive("frontend", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := contexts.Push(ctx, account.ID, api.PlanPro, b, "", false); err != nil {
		t.Fatal(err)
	}
	p, err := contexts.Propose(ctx, account.ID, api.PlanPro, "frontend", api.AgentContextProposalRequest{
		Correction: "Never use alert().", Path: "instructions/ui.md", DraftWith: offer.ID, Model: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}

	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	job, ok, err := backend.ClaimAgentContextDraft(ctx)
	if err != nil || !ok || job.ID != p.ID || job.AccountID != account.ID || job.IntegrationID != offer.ID || job.Model != "gpt-4o" ||
		job.Path != "instructions/ui.md" || job.TooLarge || len(job.Files) != 2 || job.Files[0].Path != "instructions/ui.md" ||
		job.Files[0].Text != "Use Dialog.\n" {
		t.Fatalf("claim = %+v, %t, %v", job, ok, err)
	}
	// The lease keeps a second worker off it.
	if _, ok, err := backend.ClaimAgentContextDraft(ctx); ok || err != nil {
		t.Fatalf("second claim: ok=%t err=%v", ok, err)
	}
	const diff = "--- a/instructions/ui.md\n+++ b/instructions/ui.md\n@@ -1 +1,2 @@\n Use Dialog.\n+Never use alert().\n"
	if err := backend.FinishAgentContextDraft(ctx, job.ID, diff, ""); err != nil {
		t.Fatal(err)
	}
	// apid applies it.
	if n, err := contexts.MaterializeDrafts(ctx, 10); err != nil || n != 1 {
		t.Fatalf("materialize = %d, %v", n, err)
	}
	got, err := contexts.Proposal(ctx, account.ID, "frontend", p.ID)
	if err != nil || got.Status != api.AgentContextProposalReady || got.Version == nil || *got.Version != 2 {
		t.Fatalf("proposal = %+v, %v", got, err)
	}
	// A finished draft cannot be finished again.
	if err := backend.FinishAgentContextDraft(ctx, job.ID, "", "agent_context_draft_call_failed"); err != nil {
		t.Fatal(err)
	}
	if again, _ := contexts.Proposal(ctx, account.ID, "frontend", p.ID); again.Status != api.AgentContextProposalReady {
		t.Fatalf("late finish changed the proposal: %+v", again)
	}

	// A request for fixes: outboundd claims it once with its evidence and
	// files, and apid proposes what it answers (amendment 15).
	res, err := contexts.Resolve(ctx, account.ID, "frontend", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := contexts.RecordRead(ctx, account.ID, "task-1", agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: res, Package: "frontend", Version: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := contexts.SetOutcome(ctx, account.ID, "task-1", api.AgentContextOutcomeRequest{Result: "failure", Note: "used alert()"}); err != nil {
		t.Fatal(err)
	}
	ask := func() string {
		t.Helper()
		out, err := contexts.Suggest(ctx, account.ID, "frontend", api.AgentContextSuggestionRequest{Integration: offer.ID, Model: "gpt-4o"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	first := ask()
	suggest, ok, err := backend.ClaimAgentContextSuggestion(ctx)
	if err != nil || !ok || suggest.ID != first || suggest.AccountID != account.ID || suggest.IntegrationID != offer.ID || suggest.MaxFixes != 3 ||
		len(suggest.Files) != 2 || len(suggest.Evidence.Failures) != 1 || suggest.Evidence.Failures[0].Reason != "used alert()" {
		t.Fatalf("claimed request = %+v, %t, %v", suggest, ok, err)
	}
	if _, ok, err := backend.ClaimAgentContextSuggestion(ctx); ok || err != nil {
		t.Fatalf("second claim: ok=%t err=%v", ok, err)
	}
	if err := backend.FinishAgentContextSuggestion(ctx, first, []agentcontext.SuggestedFix{{Correction: "Never use alert().", Runs: []string{"task-1"}, Topics: []string{}}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := contexts.MaterializeSuggestions(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if out, err := contexts.Suggestion(ctx, account.ID, "frontend", first); err != nil || out.State != api.AgentContextSuggestionDone || len(out.Fixes) != 1 {
		t.Fatalf("answered request = %+v, %v", out, err)
	}
	if err := backend.FinishAgentContextSuggestion(ctx, ask(), nil, "agent_context_draft_call_failed"); err != nil {
		t.Fatal(err)
	}
	expired := ask() // The failed one no longer blocks the package.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_suggestions SET created_at = now() - interval '1 hour' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := backend.ClaimAgentContextSuggestion(ctx); ok || err != nil {
		t.Fatalf("claimed an expired request: %t, %v", ok, err)
	}
	if out, err := contexts.Suggestion(ctx, account.ID, "frontend", expired); err != nil || out.State != api.AgentContextSuggestionFailed || out.ErrorCode != "agent_context_suggest_expired" || out.EndedAt == nil {
		t.Fatalf("expired request = %+v, %v", out, err)
	}
}
