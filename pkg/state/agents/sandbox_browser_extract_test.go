// adr: 20261210083758 §1, §3, §5 — an extract action is checked where every
// browser action is; its page waits in sandbox_extractions from agentd's
// hand-off to outboundd's answer, and goes when agentd ends the action or
// the session; a session runs at most SandboxBrowserExtractsPerSessionMax.
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const extractIntegration = "4f6c2a1e-7d1b-4c2a-9e3f-0a1b2c3d4e5f"

func extractArgs() *api.SandboxBrowserExtract {
	return &api.SandboxBrowserExtract{IntegrationID: extractIntegration, Model: "gpt-5-mini", Selector: "main",
		Schema: json.RawMessage(`{"type":"object","properties":{"price":{"type":"number"}}}`)}
}

func TestValidateSandboxActionExtract(t *testing.T) {
	for _, tc := range []struct {
		kind string
		a    agents.SandboxActionArgs
		want string
	}{
		{kind: "extract", a: agents.SandboxActionArgs{Extract: extractArgs()}},
		{kind: "extract", want: "needs extract.integration_id"},
		{kind: "extract", a: agents.SandboxActionArgs{Extract: extractArgs(), Screenshot: true}, want: "takes no screenshot"},
		{kind: "extract", a: agents.SandboxActionArgs{Extract: extractArgs(), Dialog: &api.SandboxBrowserDialogAnswer{}}, want: "takes no dialog answer"},
		{kind: "snapshot", a: agents.SandboxActionArgs{Extract: extractArgs()}, want: "takes no extract"},
	} {
		got := agents.ValidateSandboxAction(tc.kind, tc.a, api.SandboxNetworkWeb, 30)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("ValidateSandboxAction(%s, %+v) = %q, want %q", tc.kind, tc.a, got, tc.want)
		}
	}
}

func TestSandboxExtractionHandOff(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	args := agents.SandboxActionArgs{Extract: extractArgs()}
	a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "extract", args, "extract-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	page := api.SandboxBrowserExtractPage{URL: "https://shop.example/p/1", Title: "P1", Text: "# P1\nPrice: 19.99", Truncated: true}
	if ok, err := s.HandOffSandboxExtraction(ctx, a.ID, "tok", *a.Args.Extract, page); err != nil || ok {
		t.Fatalf("a pending action was handed off: %v, %v", ok, err)
	}
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if ok, err := s.StartSandboxAction(ctx, a.ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	if ok, err := s.HandOffSandboxExtraction(ctx, a.ID, "other", *a.Args.Extract, page); err != nil || ok {
		t.Fatalf("another lease handed it off: %v, %v", ok, err)
	}
	for range 2 { // a repeat is fine
		if ok, err := s.HandOffSandboxExtraction(ctx, a.ID, "tok", *a.Args.Extract, page); err != nil || !ok {
			t.Fatalf("hand off = %v, %v", ok, err)
		}
	}
	if ended, err := s.SandboxExtractionsToEnd(ctx, []string{sb.ID}, time.Minute); err != nil || len(ended) != 0 {
		t.Fatalf("a pending extraction is to end: %+v, %v", ended, err)
	}
	got, ok, err := s.ClaimSandboxExtraction(ctx)
	if err != nil || !ok || got.ActionID != a.ID || got.AccountID != account || got.IntegrationID != extractIntegration ||
		got.Model != "gpt-5-mini" || got.Page != page {
		t.Fatalf("claim extraction = %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := s.ClaimSandboxExtraction(ctx); err != nil || ok {
		t.Fatalf("claimed twice: %v, %v", ok, err)
	}
	usage := api.SandboxBrowserExtractUsage{InputTokens: 120, OutputTokens: 8, Calls: 1}
	if err := s.CompleteSandboxExtraction(ctx, a.ID, agents.SandboxExtractionOutcome{Data: json.RawMessage(`{"price":19.99}`),
		AIRequestID: "req-1", Usage: usage}); err != nil {
		t.Fatal(err)
	}
	ended, err := s.SandboxExtractionsToEnd(ctx, []string{sb.ID}, time.Minute)
	if err != nil || len(ended) != 1 || !ended[0].Done || string(ended[0].Outcome.Data) != `{"price": 19.99}` ||
		ended[0].Outcome.Usage != usage || ended[0].Outcome.AIRequestID != "req-1" || ended[0].Page.URL != page.URL ||
		ended[0].Page.Text != "" || !ended[0].Page.Truncated {
		t.Fatalf("to end = %+v, %v", ended, err)
	}
	if err := s.DeleteSandboxExtraction(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if ended, err := s.SandboxExtractionsToEnd(ctx, []string{sb.ID}, time.Minute); err != nil || len(ended) != 0 {
		t.Fatalf("a deleted extraction is to end: %+v, %v", ended, err)
	}
	// An answer for an extraction agentd already ended does nothing.
	if err := s.CompleteSandboxExtraction(ctx, a.ID, agents.SandboxExtractionOutcome{ErrorCode: "x", ErrorDetail: "late"}); err != nil {
		t.Fatal(err)
	}
}

// adr: 20261210083758 §3 — an extraction past the timeout is to end, and
// ending the session's open actions deletes its page.
func TestSandboxExtractionTimesOutAndGoesWithItsSession(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "extract", agents.SandboxActionArgs{Extract: extractArgs()}, "extract-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if ok, err := s.StartSandboxAction(ctx, a.ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	if ok, err := s.HandOffSandboxExtraction(ctx, a.ID, "tok", *extractArgs(), api.SandboxBrowserExtractPage{URL: "https://a.example/", Text: "x"}); err != nil || !ok {
		t.Fatalf("hand off = %v, %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_extractions SET created_at = now() - interval '5 minutes' WHERE action_id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	ended, err := s.SandboxExtractionsToEnd(ctx, []string{sb.ID}, 2*time.Minute)
	if err != nil || len(ended) != 1 || ended[0].Done {
		t.Fatalf("to end = %+v, %v", ended, err)
	}
	// As agentd ends a session: its open actions, then the session.
	if err := s.EndOpenSandboxActions(ctx, sb.ID, "tok", "pending", "running"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishSandbox(ctx, sb.ID, "tok", agents.SandboxClosed, "closed", ""); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_extractions`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("extractions left after the session ended = %d, %v", left, err)
	}
}

// adr: 20261210083758 §5 — a session runs at most
// SandboxBrowserExtractsPerSessionMax extract actions.
func TestSandboxExtractActionsHaveTheirOwnCap(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	limit := api.SandboxBrowserExtractsPerSessionMax
	for i := range limit {
		if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "extract", agents.SandboxActionArgs{Extract: extractArgs()},
			fmt.Sprintf("extract-%d", i), 200); err != nil {
			t.Fatalf("extract %d: %v", i, err)
		}
	}
	_, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "extract", agents.SandboxActionArgs{Extract: extractArgs()}, "over", 200)
	var full *agents.SandboxActionsFullError
	if !errors.As(err, &full) || !full.Extracts || full.Limit != limit {
		t.Fatalf("extract past the cap = %v", err)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "snap", 200); err != nil {
		t.Fatalf("a snapshot after the extracts: %v", err)
	}
	if th, err := s.BrowserSessionThread(ctx, account, sb.ID); err != nil || th.Extracts != limit {
		t.Fatalf("thread = %+v, %v", th, err)
	}
}

// adr: 20261210083758 §3 — the sweep deletes an extraction whose action
// ended without agentd deleting it, and one older than an hour.
func TestSweepOrphanSandboxExtractions(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "extract", agents.SandboxActionArgs{Extract: extractArgs()}, "extract-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if ok, err := s.StartSandboxAction(ctx, a.ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	if ok, err := s.HandOffSandboxExtraction(ctx, a.ID, "tok", *extractArgs(), api.SandboxBrowserExtractPage{URL: "https://a.example/", Text: "x"}); err != nil || !ok {
		t.Fatalf("hand off = %v, %v", ok, err)
	}
	if n, err := s.SweepOrphanSandboxExtractions(ctx); err != nil || n != 0 {
		t.Fatalf("swept a live extraction: %d, %v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_actions SET state = 'done', finished_at = now() WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepOrphanSandboxExtractions(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
}
