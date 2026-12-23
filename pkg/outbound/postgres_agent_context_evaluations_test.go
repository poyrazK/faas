package outbound_test

// adr: 20261218233807 — outboundd claims a replay evaluation with the
// captured turns of runs that used the base version, and stores its items.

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

func TestPostgresAgentContextEvaluationClaim(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("ctx-eval-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "openai",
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
	for i, body := range []string{"Be formal.\n", "Be friendly.\n"} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		_ = tw.WriteHeader(&tar.Header{Name: "instructions/tone.md", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
		_, _ = tw.Write([]byte(body))
		_ = tw.Close()
		b, err := agentcontext.ReadArchive("support", &buf)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := contexts.Push(ctx, account.ID, api.PlanPro, b, "", i == 0); err != nil {
			t.Fatal(err)
		}
	}
	res, err := contexts.Resolve(ctx, account.ID, "support", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Three captured turns of a run on v1: whole, truncated, and one with
	// no call ID. Only the whole one is a sample.
	capture := func(truncated bool) string {
		var id string
		if err := pool.QueryRow(ctx, `
			WITH log AS (
			    INSERT INTO outbound_ai_request_log (integration_id, caller, model, status, outcome, duration_ms, attempts, cost_millicents)
			    VALUES ($1, 'runs', 'gpt-4o', 200, 'known', 1, 1, 9) RETURNING id)
			INSERT INTO outbound_ai_request_content (log_id, integration_id, request_body, request_truncated, response_body, response_truncated,
			       response_content_type, request_path)
			SELECT id, $1, '{"messages":[]}'::bytea, $2, '{}'::bytea, false, 'application/json', '/v1/chat/completions' FROM log
			RETURNING log_id::text`, offer.ID, truncated).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if err := contexts.RecordRead(ctx, account.ID, "task-1", agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: res}); err != nil {
		t.Fatal(err)
	}
	whole := capture(false)
	for _, callID := range []string{whole, capture(true), ""} {
		if err := contexts.RecordTurn(ctx, agentcontext.Turn{AccountID: account.ID, RunKey: "task-1", Source: "header", IntegrationID: offer.ID,
			CallID: callID, Model: "gpt-4o", UsageKnown: true, InputTokens: 10, ContentKept: true}); err != nil {
			t.Fatal(err)
		}
	}
	e, err := contexts.CreateEvaluation(ctx, account.ID, "support", api.AgentContextEvaluationRequest{Version: 2, JudgeIntegration: offer.ID, JudgeModel: "gpt-4o-mini"})
	if err != nil {
		t.Fatal(err)
	}

	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	job, ok, err := backend.ClaimAgentContextEvaluation(ctx)
	if err != nil || !ok || job.ID != e.ID || job.Package != "support" || job.BaseVersion != 1 || job.CandidateVersion != 2 ||
		job.JudgeIntegrationID != offer.ID || len(job.Samples) != 1 {
		t.Fatalf("claim = %+v, %t, %v", job, ok, err)
	}
	if s := job.Samples[0]; s.RunKey != "task-1" || s.Turn != 1 || s.IntegrationID != offer.ID || s.RequestPath != "/v1/chat/completions" ||
		s.CostMillicents != 9 || string(s.RequestBody) != `{"messages":[]}` {
		t.Fatalf("sample = %+v", s)
	}
	if _, ok, err := backend.ClaimAgentContextEvaluation(ctx); ok || err != nil {
		t.Fatalf("second claim: ok=%t err=%v", ok, err)
	}
	items := []outbound.AgentContextEvaluationItem{{RunKey: "task-1", Turn: 1, Verdict: api.OutboundAIEvaluationItemWin, CandidateStatus: 200,
		BaseCostMillicents: 9, CandidateCostMillicents: 8}}
	if err := backend.FinishAgentContextEvaluation(ctx, job, items, 2, ""); err != nil {
		t.Fatal(err)
	}
	got, err := contexts.Evaluation(ctx, account.ID, "support", e.ID)
	if err != nil || got.State != api.AgentContextEvaluationDone || got.Pass == nil || !*got.Pass || got.Wins != 1 || got.Skipped != 2 ||
		len(got.Items) != 1 || got.Items[0].CandidateCostMillicents != 8 {
		t.Fatalf("finished = %+v, %v", got, err)
	}
	// A second finish leaves the evaluation as it is.
	if err := backend.FinishAgentContextEvaluation(ctx, job, nil, 0, "agent_context_evaluation_no_turns"); err != nil {
		t.Fatal(err)
	}
	if again, _ := contexts.Evaluation(ctx, account.ID, "support", e.ID); again.State != api.AgentContextEvaluationDone {
		t.Fatalf("late finish changed the evaluation: %+v", again)
	}
}
