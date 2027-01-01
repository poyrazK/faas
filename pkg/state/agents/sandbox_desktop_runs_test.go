package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agents "github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261215080439 §1–§5 — a run goes queued → thinking (outboundd's
// claim) → acting (a stored turn) → waiting_for_person and back → thinking
// (agentd's results) → succeeded; a session takes one active run at a time,
// once per Idempotency-Key.
func TestSandboxDesktopRunLifecycle(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web",
		DesktopResolution: "1280x800"})
	req := api.SandboxDesktopRunRequest{Goal: "export the leads", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11",
		Model: "claude-sonnet-5-5", MaxSteps: 5}
	typed := []agents.SandboxDesktopRunTypedCredential{{Name: "crm", Hosts: []string{"crm.example.com"}}}
	id, existing, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", req, typed, 20, 20)
	if err != nil || existing || id == "" {
		t.Fatalf("create = %q, %v, %v", id, existing, err)
	}
	if again, existing, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", req, typed, 20, 20); err != nil || !existing || again != id {
		t.Fatalf("a retried create = %q, %v, %v", again, existing, err)
	}
	var active *agents.SandboxDesktopRunActiveError
	if _, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k2", req, nil, 20, 20); !errors.As(err, &active) || active.RunID != id {
		t.Fatalf("a second active run = %v", err)
	}
	if _, _, err := s.CreateSandboxDesktopRun(ctx, other, sb.ID, "k3", req, nil, 20, 20); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's session = %v", err)
	}
	// Amendment 4: the account's active runs are capped across its sessions;
	// a retried create still answers with its run.
	sb2 := admitSandbox(t, s, agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web",
		DesktopResolution: "1280x800"})
	var busy *agents.SandboxDesktopRunsBusyError
	if _, _, err := s.CreateSandboxDesktopRun(ctx, account, sb2.ID, "k6", req, nil, 20, 1); !errors.As(err, &busy) || busy.Active != 1 {
		t.Fatalf("a run past the account's active cap = %v", err)
	}
	if again, existing, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", req, typed, 20, 1); err != nil || !existing || again != id {
		t.Fatalf("a retried create at the cap = %q, %v, %v", again, existing, err)
	}
	// At the cap, a session that takes no run still says why.
	if _, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k7", req, nil, 20, 1); !errors.As(err, &active) || active.RunID != id {
		t.Fatalf("a second run on a busy session at the cap = %v", err)
	}
	if list, err := s.ListSandboxDesktopRuns(ctx, account, sb2.ID, 20); err != nil || len(list) != 0 {
		t.Fatalf("a run past the cap was kept: %+v, %v", list, err)
	}
	// A closed desktop's run frees its slot before the sweep fails it.
	sb3 := admitSandbox(t, s, agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web",
		DesktopResolution: "1280x800"})
	closing, _, err := s.CreateSandboxDesktopRun(ctx, account, sb3.ID, "k8", req, nil, 20, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='failed', closed_at=now() WHERE id=$1::uuid`, sb3.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateSandboxDesktopRun(ctx, account, sb3.ID, "k9", req, nil, 20, 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a run on an ended session at the cap = %v", err)
	}
	freed, _, err := s.CreateSandboxDesktopRun(ctx, account, sb2.ID, "k10", req, nil, 20, 2)
	if err != nil {
		t.Fatalf("a run after a desktop closed = %v", err)
	}
	if ok, err := s.CancelSandboxDesktopRun(ctx, account, sb2.ID, freed); err != nil || !ok {
		t.Fatalf("cancel = %v, %v", ok, err)
	}
	if n, err := s.FailSandboxDesktopRunsOfEndedSessions(ctx); err != nil || n != 1 {
		t.Fatalf("sweep of %s = %d, %v", closing, n, err)
	}

	c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
	if err != nil || !found || c.ID != id || c.Steps != 0 || len(c.TypedCredentials) != 1 || c.TypedCredentials[0].Name != "crm" {
		t.Fatalf("claim = %+v, %v, %v", c, found, err)
	}
	if _, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute); err != nil || found {
		t.Fatalf("a held run was claimed twice: %v, %v", found, err)
	}
	content := json.RawMessage(`[{"type":"tool_use","id":"tu_1","name":"screenshot","toolset_name":"computer","input":{}},` +
		`{"type":"tool_use","id":"tu_2","name":"request_help","input":{"reason":"sign_in"}}]`)
	usage := api.SandboxDesktopRunUsage{Calls: 1, InputTokens: 100, OutputTokens: 20}
	if ok, err := s.RecordSandboxDesktopRunTurn(ctx, c, agents.SandboxDesktopRunTurn{Content: content, Note: "looking", Usage: usage}); err != nil || !ok {
		t.Fatalf("record turn = %v, %v", ok, err)
	}
	run, err := s.GetSandboxDesktopRun(ctx, account, sb.ID, id)
	if err != nil || run.State != api.SandboxDesktopRunActing || run.Steps != 1 || run.Usage.Calls != 1 {
		t.Fatalf("after a turn = %+v, %v", run, err)
	}

	acting, err := s.SandboxDesktopRunsToAct(ctx, []string{sb.ID})
	if err != nil || len(acting) != 1 || acting[0].ID != id || acting[0].Steps != 1 || len(acting[0].Results) != 0 {
		t.Fatalf("to act = %+v, %v", acting, err)
	}
	r := acting[0]
	shot := agents.SandboxDesktopRunResult{ToolUseID: "tu_1", Toolset: "computer", Member: "screenshot", Seq: 3, Image: "aGVsbG8=", ShotSeq: 3}
	if ok, err := s.SaveSandboxDesktopRunResults(ctx, r, []agents.SandboxDesktopRunResult{shot}, false); err != nil || !ok {
		t.Fatalf("partial results = %v, %v", ok, err)
	}
	if ok, err := s.WaitSandboxDesktopRun(ctx, r, "sign_in"); err != nil || !ok {
		t.Fatalf("wait = %v, %v", ok, err)
	}
	if run, _ = s.GetSandboxDesktopRun(ctx, account, sb.ID, id); run.State != api.SandboxDesktopRunWaitingForPerson ||
		run.HelpReason != "sign_in" || run.HelpAskedAt == nil {
		t.Fatalf("waiting = %+v", run)
	}
	if acting, _ = s.SandboxDesktopRunsToAct(ctx, []string{sb.ID}); len(acting) != 1 || len(acting[0].Results) != 1 {
		t.Fatalf("a waiting run's saved results = %+v", acting)
	}
	if ok, err := s.ResumeSandboxDesktopRun(ctx, r); err != nil || !ok {
		t.Fatalf("resume = %v, %v", ok, err)
	}
	help := agents.SandboxDesktopRunResult{ToolUseID: "tu_2", Member: "request_help", Text: "The person handed the desktop back."}
	if ok, err := s.SaveSandboxDesktopRunResults(ctx, r, []agents.SandboxDesktopRunResult{shot, help}, true); err != nil || !ok {
		t.Fatalf("results = %v, %v", ok, err)
	}
	if run, _ = s.GetSandboxDesktopRun(ctx, account, sb.ID, id); run.State != api.SandboxDesktopRunThinking || run.HelpReason != "" {
		t.Fatalf("after results = %+v", run)
	}

	c, found, err = s.ClaimSandboxDesktopRun(ctx, time.Minute)
	if err != nil || !found || c.ID != id || c.Steps != 1 {
		t.Fatalf("second claim = %+v, %v, %v", c, found, err)
	}
	answer := "42 leads exported"
	// Each report carries only the usage since the last one; the run sums them.
	usage.Calls, usage.InputTokens = 1, 300
	if ok, err := s.FinishClaimedSandboxDesktopRun(ctx, c, agents.SandboxDesktopRunOutcome{Answer: &answer, Usage: usage}); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	run, err = s.GetSandboxDesktopRun(ctx, account, sb.ID, id)
	if err != nil || run.State != api.SandboxDesktopRunSucceeded || run.Answer == nil || *run.Answer != answer ||
		run.FinishedAt == nil || run.Usage.Calls != 2 || run.Usage.InputTokens != 400 {
		t.Fatalf("finished = %+v, %v", run, err)
	}
	if active, err := s.ActiveSandboxDesktopRun(ctx, sb.ID); err != nil || active != "" {
		t.Fatalf("an ended run is still active: %q, %v", active, err)
	}
	steps, err := s.SandboxDesktopRunSteps(ctx, id)
	if err != nil || len(steps) != 1 || !steps[0].Acted || len(steps[0].Results) != 2 || steps[0].Note != "looking" {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	// Finishing cleared the run's screenshots, so the catch-up sweep finds none.
	if n, err := s.ClearEndedSandboxDesktopRunImages(ctx, 10); err != nil || n != 0 {
		t.Fatalf("clear images = %d, %v", n, err)
	}
	if steps, _ = s.SandboxDesktopRunSteps(ctx, id); steps[0].Results[0].Image != "" || steps[0].Results[0].ShotSeq != 3 {
		t.Fatalf("an ended run kept its screenshot bytes: %+v", steps[0].Results[0])
	}

	// A second run, cancelled while queued; a full session takes no more.
	next, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k4", req, nil, 20, 20)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CancelSandboxDesktopRun(ctx, account, sb.ID, next); err != nil || !ok {
		t.Fatalf("cancel = %v, %v", ok, err)
	}
	if run, _ = s.GetSandboxDesktopRun(ctx, account, sb.ID, next); run.State != api.SandboxDesktopRunCancelled {
		t.Fatalf("cancelled = %+v", run)
	}
	if _, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k5", req, nil, 2, 20); !errors.Is(err, agents.ErrSandboxDesktopRunsFull) {
		t.Fatalf("a full session = %v", err)
	}
	if list, err := s.ListSandboxDesktopRuns(ctx, account, sb.ID, 20); err != nil || len(list) != 2 || list[0].ID != next {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

// adr: 20261223230500 §1, §4, §8 — a browser session's run keeps its view
// and its rule for risky steps, may wait for a payment, and its
// browser_help_status polls count against no action cap.
func TestSandboxBrowserRunStorage(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Preset: "codex", RAMMB: 1024, NetworkMode: "web", Browser: true})
	req := api.SandboxDesktopRunRequest{Goal: "find the price", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11",
		Model: "claude-sonnet-5-5", MaxSteps: 5, View: api.SandboxBrowserRunViewText, Confirm: api.SandboxBrowserRunConfirmNever}
	id, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", req, nil, 20, 20)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.GetSandboxDesktopRun(ctx, account, sb.ID, id)
	if err != nil || run.View != req.View || run.Confirm != req.Confirm {
		t.Fatalf("run = %+v, %v", run, err)
	}
	c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
	if err != nil || !found || c.View != req.View || c.Confirm != req.Confirm {
		t.Fatalf("claim = %+v, %v, %v", c, found, err)
	}
	content := json.RawMessage(`[{"type":"tool_use","id":"t1","name":"request_help","input":{"reason":"payment"}}]`)
	if ok, err := s.RecordSandboxDesktopRunTurn(ctx, c, agents.SandboxDesktopRunTurn{Content: content}); err != nil || !ok {
		t.Fatalf("turn = %v, %v", ok, err)
	}
	acting, err := s.SandboxDesktopRunsToAct(ctx, []string{sb.ID})
	if err != nil || len(acting) != 1 {
		t.Fatalf("to act = %+v, %v", acting, err)
	}
	// The turn's only call is request_help, so the run parks with no result:
	// the column takes an empty array, not null.
	if ok, err := s.SaveSandboxDesktopRunResults(ctx, acting[0], nil, false); err != nil || !ok {
		t.Fatalf("save no results = %v, %v", ok, err)
	}
	if ok, err := s.WaitSandboxDesktopRun(ctx, acting[0], api.SandboxHelpReasonPayment); err != nil || !ok {
		t.Fatalf("wait for a payment = %v, %v", ok, err)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "a1", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "a2", 1); !errors.Is(err, agents.ErrSandboxActionsFull) {
		t.Fatalf("a full session = %v", err)
	}
	for _, key := range []string{"s1", "s2"} {
		if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, api.SandboxBrowserActionHelpStatus, agents.SandboxActionArgs{}, key, 1); err != nil {
			t.Fatalf("a help poll at the cap = %v", err)
		}
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "a3", 2); err != nil {
		t.Fatalf("help polls took action slots: %v", err)
	}
}

// adr: 20261223230500 §3 — a hosted run waits for a hand-back, so each of its
// requests asks the person, also within the interval; only a CAPTCHA whose
// alert just went out is not asked about twice.
func TestSandboxBrowserRunAsksEachTime(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Preset: "codex", RAMMB: 1024, NetworkMode: "web", Browser: true})
	if _, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", api.SandboxDesktopRunRequest{Goal: "buy a mug",
		IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "claude-sonnet-5-5", MaxSteps: 5, View: api.SandboxBrowserRunViewText,
		Confirm: api.SandboxBrowserRunConfirmAsk}, nil, 20, 20); err != nil {
		t.Fatal(err)
	}
	c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
	if err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if ok, err := s.RecordSandboxDesktopRunTurn(ctx, c, agents.SandboxDesktopRunTurn{
		Content: json.RawMessage(`[{"type":"tool_use","id":"t1","name":"request_help","input":{"reason":"sign_in"}}]`)}); err != nil || !ok {
		t.Fatalf("turn = %v, %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='starting', lease_token='test',
		lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	const every = 15 * time.Minute
	for _, step := range []struct {
		reason string
		alert  bool
		want   bool
	}{{reason: "sign_in", want: true}, {reason: "confirmation", want: true}, {reason: "captcha", alert: true, want: false}, {reason: "confirmation", want: true}} {
		if step.alert {
			if _, err := s.RecordSandboxBrowserChallenge(ctx, sb.ID, "test", "hcaptcha", "https://shop.example", every); err != nil {
				t.Fatal(err)
			}
		}
		asked, err := s.RecordSandboxBrowserHelp(ctx, sb.ID, "test", step.reason, "https://shop.example", every)
		if err != nil || asked != step.want {
			t.Fatalf("asked for %s = %v, %v, want %v", step.reason, asked, err, step.want)
		}
	}
}

// adr: 20261215080439 §5 — a turn whose only call is request_help parks with
// no result, and a hosted run notifies a person each time it asks; an agent
// that drives the desktop itself still asks at most once per interval.
func TestSandboxDesktopRunAsksEachTime(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web",
		DesktopResolution: "1280x800"})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='starting', lease_token='test',
		lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	ask := func(want bool) {
		t.Helper()
		asked, err := s.RecordSandboxDesktopHelp(ctx, sb.ID, "test", "sign_in", "https://crm.example.com", 15*time.Minute)
		if err != nil || asked != want {
			t.Fatalf("asked = %v, %v, want %v", asked, err, want)
		}
	}
	ask(true)
	ask(false)

	id, _, err := s.CreateSandboxDesktopRun(ctx, account, sb.ID, "k1", api.SandboxDesktopRunRequest{Goal: "export the leads",
		IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "claude-sonnet-5-5", MaxSteps: 5}, nil, 20, 20)
	if err != nil {
		t.Fatal(err)
	}
	c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
	if err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if ok, err := s.RecordSandboxDesktopRunTurn(ctx, c, agents.SandboxDesktopRunTurn{
		Content: json.RawMessage(`[{"type":"tool_use","id":"t1","name":"request_help","input":{"reason":"sign_in"}}]`)}); err != nil || !ok {
		t.Fatalf("turn = %v, %v", ok, err)
	}
	ask(true)
	ask(true)

	acting, err := s.SandboxDesktopRunsToAct(ctx, []string{sb.ID})
	if err != nil || len(acting) != 1 {
		t.Fatalf("to act = %+v, %v", acting, err)
	}
	if ok, err := s.SaveSandboxDesktopRunResults(ctx, acting[0], nil, false); err != nil || !ok {
		t.Fatalf("save no results = %v, %v", ok, err)
	}
	if ok, err := s.WaitSandboxDesktopRun(ctx, acting[0], "sign_in"); err != nil || !ok {
		t.Fatalf("wait = %v, %v", ok, err)
	}
	if run, err := s.GetSandboxDesktopRun(ctx, account, sb.ID, id); err != nil || run.State != api.SandboxDesktopRunWaitingForPerson {
		t.Fatalf("after asking = %+v, %v", run, err)
	}
	ask(false)
}

// adr: 20261215080439 amendment 4 — an account's active runs stop at its
// plan's SandboxDesktopRunsActiveMax across its desktops, also when creates
// race for the last slot, and a finished run gives its slot back.
func TestSandboxDesktopRunsActiveCapPerPlan(t *testing.T) {
	for _, plan := range []api.Plan{api.PlanPro, api.PlanScale} {
		t.Run(string(plan), func(t *testing.T) {
			_, s := agentdFixture(t)
			ctx := context.Background()
			limit := api.SandboxDesktopRunsActiveMax[plan.PlanIndex()]
			if limit < 2 {
				t.Fatalf("the %s plan's cap is %d", plan, limit)
			}
			req := api.SandboxDesktopRunRequest{Goal: "export the leads", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11",
				Model: "claude-sonnet-5-5", MaxSteps: 5}
			create := func(accountID, session string) (string, error) {
				id, _, err := s.CreateSandboxDesktopRun(ctx, accountID, session, "k", req, nil, 20, limit)
				return id, err
			}
			desktop := func(accountID string) string {
				return admitSandbox(t, s, agents.SandboxAdmission{AccountID: accountID, Preset: api.SandboxPresetDesktop, RAMMB: 2048,
					NetworkMode: "web", DesktopResolution: "1280x800"}).ID
			}

			// Each desktop asks at once: exactly the cap's worth start.
			const extra = 4
			sessions := make([]string, limit+extra)
			for i := range sessions {
				sessions[i] = desktop(account)
			}
			ids, errs := make([]string, len(sessions)), make([]error, len(sessions))
			var wg sync.WaitGroup
			for i, session := range sessions {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ids[i], errs[i] = create(account, session)
				}()
			}
			wg.Wait()
			var refused []string
			for i, err := range errs {
				var busy *agents.SandboxDesktopRunsBusyError
				switch {
				case err == nil:
				case errors.As(err, &busy) && busy.Active == limit:
					refused = append(refused, sessions[i])
				default:
					t.Fatalf("create %d = %q, %v", i, ids[i], err)
				}
			}
			if len(refused) != extra {
				t.Fatalf("%d of %d creates were refused, want %d", len(refused), len(sessions), extra)
			}

			// A run that finished gives back one slot, no more.
			answer := "done"
			c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
			if err != nil || !found {
				t.Fatalf("claim = %v, %v", found, err)
			}
			if ok, err := s.FinishClaimedSandboxDesktopRun(ctx, c, agents.SandboxDesktopRunOutcome{Answer: &answer}); err != nil || !ok {
				t.Fatalf("finish = %v, %v", ok, err)
			}
			if _, err := create(account, refused[0]); err != nil {
				t.Fatalf("a run in the freed slot = %v", err)
			}
			var busy *agents.SandboxDesktopRunsBusyError
			if _, err := create(account, refused[1]); !errors.As(err, &busy) || busy.Active != limit {
				t.Fatalf("a run past the refilled cap = %v", err)
			}

			// Another account's runs are not counted with these.
			if _, err := create(other, desktop(other)); err != nil {
				t.Fatalf("another account's run at the cap = %v", err)
			}
		})
	}
}

// adr: 20261223230500 §6 — one call admits a session and its run together or
// not at all, and the session is asked to close once the run ends.
func TestCreateSandboxWithRun(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	a := sandboxAdmission(agents.SandboxAdmission{Preset: "codex", RAMMB: 2048, NetworkMode: "web", Browser: true})
	req := api.SandboxDesktopRunRequest{Goal: "find the price", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11",
		Model: "claude-sonnet-5-5", MaxSteps: 5, View: api.SandboxBrowserRunViewText, Confirm: api.SandboxBrowserRunConfirmAsk}
	typed := []agents.SandboxDesktopRunTypedCredential{{Name: "shop", Hosts: []string{"shop.example.com"}}}
	const start = "https://shop.example.com/a"
	held, heldRun, err := s.CreateSandboxWithRun(ctx, a, req, typed, start, 2)
	if err != nil || !held.Browser {
		t.Fatalf("create = %+v, %v", held, err)
	}
	if run, err := s.GetSandboxDesktopRun(ctx, account, held.ID, heldRun); err != nil || run.StartURL != start || run.State != api.SandboxDesktopRunQueued {
		t.Fatalf("run = %+v, %v", run, err)
	}
	waiting, waitingRun, err := s.CreateSandboxWithRun(ctx, a, req, typed, start, 2)
	if err != nil {
		t.Fatal(err)
	}
	sessions := func() (n int) {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_sessions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := sessions()
	var busy *agents.SandboxDesktopRunsBusyError
	if _, _, err := s.CreateSandboxWithRun(ctx, a, req, typed, start, 2); !errors.As(err, &busy) || busy.Active != 2 {
		t.Fatalf("a run past the cap = %v", err)
	}
	if after := sessions(); after != before {
		t.Fatalf("a refused run left a session: %d, then %d", before, after)
	}
	if c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute); err != nil || !found || c.ID != heldRun || c.StartURL != start ||
		len(c.TypedCredentials) != 1 || c.TypedCredentials[0].Name != "shop" {
		t.Fatalf("claim = %+v, %v, %v", c, found, err)
	}

	// A run in an open session never closes it.
	open := admitSandbox(t, s, agents.SandboxAdmission{Preset: "codex", RAMMB: 2048, NetworkMode: "web", Browser: true})
	openRun, _, err := s.CreateSandboxDesktopRun(ctx, account, open.ID, "k1", req, nil, 20, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready' WHERE id = ANY($1::text[]::uuid[])`, []string{held.ID, open.ID}); err != nil {
		t.Fatal(err)
	}
	ids := []string{held.ID, open.ID}
	if n, err := s.CloseSessionsOfEndedOneCallRuns(ctx, ids); err != nil || n != 0 {
		t.Fatalf("closed %d sessions of active runs, %v", n, err)
	}
	for id, run := range map[string]string{held.ID: heldRun, open.ID: openRun, waiting.ID: waitingRun} {
		if ok, err := s.CancelSandboxDesktopRun(ctx, account, id, run); err != nil || !ok {
			t.Fatalf("cancel %s = %v, %v", run, ok, err)
		}
	}
	if n, err := s.CloseSessionsOfEndedOneCallRuns(ctx, ids); err != nil || n != 1 {
		t.Fatalf("closed %d sessions of ended runs, %v; want the one-call run's", n, err)
	}
	// The sweep closes the one no replica holds, and asks nothing twice.
	if closed, asked, err := s.CloseEndedRunSandboxSessions(ctx); err != nil || closed != 1 || asked != 0 {
		t.Fatalf("sweep = %d closed, %d asked, %v", closed, asked, err)
	}
	for id, want := range map[string]string{held.ID: "ready true run_ended ", open.ID: "ready false  ", waiting.ID: "closed false  run_ended"} {
		var got string
		if err := pool.QueryRow(ctx, `SELECT concat(state, ' ', CASE WHEN close_requested_at IS NULL THEN 'false' ELSE 'true' END, ' ',
			close_reason_code, ' ', outcome_code) FROM sandbox_sessions WHERE id=$1::uuid`, id).Scan(&got); err != nil || got != want {
			t.Errorf("session %s = %q, %v; want %q", id, got, err, want)
		}
	}
}

// adr: 20261215080439 amendment 8 — a one-call run with an output folder is
// held, still acting, while agentd stores its files, and then ends as the
// model ended it. No model claims it meanwhile, a session that ends first
// ends it without them, and the contents are due for deletion once.
func TestSandboxDesktopRunFiles(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	req := api.SandboxDesktopRunRequest{Goal: "export the leads", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11",
		Model: "claude-sonnet-5-5", MaxSteps: 5, FilesMode: api.SandboxDesktopRunFilesDownloads}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// start opens a run and takes it through one turn, to the model's end.
	start := func(req api.SandboxDesktopRunRequest) (string, agents.ClaimedSandboxDesktopRun) {
		t.Helper()
		sb, id, err := s.CreateSandboxWithRun(ctx, sandboxAdmission(agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048,
			NetworkMode: "web", DesktopResolution: "1280x800"}), req, nil, "", 20)
		if err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE sandbox_sessions SET state='ready' WHERE id=$1::uuid`, sb.ID)
		c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
		if err != nil || !found || c.ID != id || c.FilesMode != req.FilesMode {
			t.Fatalf("claim = %+v, %v, %v", c, found, err)
		}
		content := json.RawMessage(`[{"type":"tool_use","id":"t1","name":"screenshot","toolset_name":"computer","input":{}}]`)
		if ok, err := s.RecordSandboxDesktopRunTurn(ctx, c, agents.SandboxDesktopRunTurn{Content: content}); err != nil || !ok {
			t.Fatalf("record = %v, %v", ok, err)
		}
		acting, err := s.SandboxDesktopRunsToAct(ctx, []string{sb.ID})
		if err != nil || len(acting) != 1 || acting[0].FilesMode != req.FilesMode || acting[0].Ending {
			t.Fatalf("to act = %+v, %v", acting, err)
		}
		if ok, err := s.SaveSandboxDesktopRunResults(ctx, acting[0], []agents.SandboxDesktopRunResult{{ToolUseID: "t1"}}, true); err != nil || !ok {
			t.Fatalf("results = %v, %v", ok, err)
		}
		if c, found, err = s.ClaimSandboxDesktopRun(ctx, time.Minute); err != nil || !found || c.ID != id || c.Steps != 1 {
			t.Fatalf("second claim = %+v, %v, %v", c, found, err)
		}
		return sb.ID, c
	}
	get := func(session, id string) agents.SandboxDesktopRun {
		t.Helper()
		run, err := s.GetSandboxDesktopRun(ctx, account, session, id)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	answer := "42 leads exported"
	finish := func(c agents.ClaimedSandboxDesktopRun, o agents.SandboxDesktopRunOutcome) {
		t.Helper()
		if ok, err := s.FinishClaimedSandboxDesktopRun(ctx, c, o); err != nil || !ok {
			t.Fatalf("finish = %v, %v", ok, err)
		}
	}
	missed := false
	good := agents.SandboxDesktopRunOutcome{Answer: &answer, Usage: api.SandboxDesktopRunUsage{Calls: 1, InputTokens: 300},
		GoalReached: &missed, GoalProblem: "3 leads have no email"}
	// said is what the model said of the goal (amendment 12).
	said := func(run agents.SandboxDesktopRun) bool {
		return run.GoalReached != nil && !*run.GoalReached && run.GoalProblem == good.GoalProblem
	}

	sess, c := start(req)
	finish(c, good)
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunActing || run.FinishedAt != nil || run.Answer != nil || run.Usage.InputTokens != 300 {
		t.Fatalf("held = %+v", run)
	}
	if n, err := s.CloseSessionsOfEndedOneCallRuns(ctx, []string{sess}); err != nil || n != 0 {
		t.Fatalf("closed the desktop before its files were stored: %d, %v", n, err)
	}
	if acting, err := s.SandboxDesktopRunsToAct(ctx, []string{sess}); err != nil || len(acting) != 1 || !acting[0].Ending {
		t.Fatalf("to act = %+v, %v", acting, err)
	}
	// The session's action cap does not stop its files.
	for i := range 2 {
		if _, _, err := s.CreateSandboxAPIAction(ctx, account, sess, api.SandboxDesktopActionRunFiles, agents.SandboxActionArgs{Text: "collect"},
			fmt.Sprint("files-", i), 1); err != nil {
			t.Fatalf("files action %d = %v", i, err)
		}
	}
	kept := agents.SandboxDesktopRunFiles{LeftOut: 2, Kept: []agents.SandboxDesktopRunFile{{Name: "leads.csv", Size: 9, SHA256: "sha256:aa", Key: "k1"}}}
	if ok, err := s.EndHeldSandboxDesktopRun(ctx, c.ID, kept); err != nil || !ok {
		t.Fatalf("end held = %v, %v", ok, err)
	}
	run := get(sess, c.ID)
	if run.State != api.SandboxDesktopRunSucceeded || run.FinishedAt == nil || run.Answer == nil || *run.Answer != answer || run.ErrorCode != "" ||
		run.Data != nil || run.Usage.Calls != 1 || run.Files.LeftOut != 2 || len(run.Files.Kept) != 1 ||
		run.Files.Kept[0] != kept.Kept[0] || run.Files.Deleted || !said(run) {
		t.Fatalf("ended = %+v", run)
	}
	if ok, err := s.EndHeldSandboxDesktopRun(ctx, c.ID, kept); err != nil || ok {
		t.Fatalf("ended twice: %v, %v", ok, err)
	}
	if n, err := s.CloseSessionsOfEndedOneCallRuns(ctx, []string{sess}); err != nil || n != 1 {
		t.Fatalf("closed %d ended desktops, %v", n, err)
	}

	// Contents are due once, after their retention; the run still lists them.
	const week = 7 * 24 * time.Hour
	if due, err := s.ExpiredSandboxDesktopRunFiles(ctx, week, 10); err != nil || len(due) != 0 {
		t.Fatalf("due at once: %v, %v", due, err)
	}
	exec(`UPDATE sandbox_desktop_runs SET finished_at = now() - interval '8 days' WHERE id=$1::uuid`, c.ID)
	if due, err := s.ExpiredSandboxDesktopRunFiles(ctx, week, 10); err != nil || len(due) != 1 || !slices.Equal(due[c.ID], []string{"k1"}) {
		t.Fatalf("due = %v, %v", due, err)
	}
	if err := s.MarkSandboxDesktopRunFilesDeleted(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if due, err := s.ExpiredSandboxDesktopRunFiles(ctx, week, 10); err != nil || len(due) != 0 || !get(sess, c.ID).Files.Deleted {
		t.Fatalf("due again: %v, %v", due, err)
	}

	// A failed run keeps its files too, and its error.
	sess, c = start(req)
	finish(c, agents.SandboxDesktopRunOutcome{ErrorCode: api.CodeSandboxDesktopRunStepLimit, ErrorDetail: "the run took its 5 steps"})
	if ok, err := s.EndHeldSandboxDesktopRun(ctx, c.ID, agents.SandboxDesktopRunFiles{Error: "no room"}); err != nil || !ok {
		t.Fatalf("end held = %v, %v", ok, err)
	}
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunFailed || run.ErrorCode != api.CodeSandboxDesktopRunStepLimit ||
		run.ErrorDetail != "the run took its 5 steps" || run.Files.Error != "no room" || len(run.Files.Kept) != 0 {
		t.Fatalf("a failed run = %+v", run)
	}

	// A schema answer comes through as data alone.
	sess, c = start(req)
	finish(c, agents.SandboxDesktopRunOutcome{Data: json.RawMessage(`{"rows":42}`)})
	if ok, err := s.EndHeldSandboxDesktopRun(ctx, c.ID, agents.SandboxDesktopRunFiles{}); err != nil || !ok {
		t.Fatalf("end held = %v, %v", ok, err)
	}
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunSucceeded || run.Answer != nil || !strings.Contains(string(run.Data), "42") ||
		run.GoalReached != nil {
		t.Fatalf("a schema answer = %+v", run)
	}

	// Cancelled while its files were being stored.
	sess, c = start(req)
	finish(c, good)
	if ok, err := s.CancelSandboxDesktopRun(ctx, account, sess, c.ID); err != nil || !ok {
		t.Fatalf("cancel = %v, %v", ok, err)
	}
	if ok, err := s.EndHeldSandboxDesktopRun(ctx, c.ID, kept); err != nil || ok || get(sess, c.ID).State != api.SandboxDesktopRunCancelled {
		t.Fatalf("a cancelled run took files: %v, %v", ok, err)
	}

	// The desktop ended first: the run keeps its answer.
	sess, c = start(req)
	finish(c, good)
	exec(`UPDATE sandbox_sessions SET state='failed', closed_at=now() WHERE id=$1::uuid`, sess)
	if n, err := s.FailSandboxDesktopRunsOfEndedSessions(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunSucceeded || run.Answer == nil || run.ErrorCode != "" || run.Files.Error == "" || !said(run) {
		t.Fatalf("after its desktop ended = %+v", run)
	}

	// A run agentd fails itself is held the same way while its desktop is
	// live, and nothing else moves it then.
	sess, c = start(req)
	exec(`UPDATE sandbox_desktop_runs SET state='acting', claimed_at=NULL WHERE id=$1::uuid`, c.ID)
	if ok, err := s.FailActingSandboxDesktopRun(ctx, c.ID, api.CodeSandboxDesktopRunFailed, "out of actions"); err != nil || !ok || get(sess, c.ID).State != api.SandboxDesktopRunActing {
		t.Fatalf("fail = %v, %v: %+v", ok, err, get(sess, c.ID))
	}
	if ok, err := s.FailActingSandboxDesktopRun(ctx, c.ID, api.CodeSandboxDesktopRunFailed, "again"); err != nil || ok {
		t.Fatalf("failed a held run: %v, %v", ok, err)
	}
	acting := agents.ActingSandboxDesktopRun{ID: c.ID, Steps: c.Steps}
	if ok, err := s.SaveSandboxDesktopRunResults(ctx, acting, nil, true); err != nil || ok {
		t.Fatalf("a stale worker moved a held run: %v, %v", ok, err)
	}
	if keeps, err := s.SandboxDesktopRunKeepsFiles(ctx, c.ID); err != nil || keeps {
		t.Fatalf("keeps files before it ended: %v, %v", keeps, err)
	}
	if ok, err := s.EndHeldSandboxDesktopRun(ctx, c.ID, kept); err != nil || !ok {
		t.Fatalf("end held = %v, %v", ok, err)
	}
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunFailed || run.ErrorDetail != "out of actions" || len(run.Files.Kept) != 1 {
		t.Fatalf("a run agentd failed = %+v", run)
	}
	if keeps, err := s.SandboxDesktopRunKeepsFiles(ctx, c.ID); err != nil || !keeps {
		t.Fatalf("keeps files = %v, %v", keeps, err)
	}

	// What a collect stored for a cancelled run is found an hour later, once.
	sess, c = start(req)
	finish(c, good)
	collect, _, err := s.CreateSandboxAPIAction(ctx, account, sess, api.SandboxDesktopActionRunFiles,
		agents.SandboxActionArgs{Text: api.SandboxDesktopRunFilesCollect}, "collect", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CancelSandboxDesktopRun(ctx, account, sess, c.ID); err != nil || !ok {
		t.Fatalf("cancel = %v, %v", ok, err)
	}
	if lost, err := s.LostSandboxDesktopRunFiles(ctx, time.Hour, 10); err != nil || len(lost) != 0 {
		t.Fatalf("lost at once: %v, %v", lost, err)
	}
	exec(`UPDATE sandbox_desktop_runs SET finished_at = now() - interval '2 hours' WHERE id=$1::uuid`, c.ID)
	want := agents.LostSandboxDesktopRunFiles{RunID: c.ID, AccountID: account, SessionID: sess, ActionID: collect.ID}
	if lost, err := s.LostSandboxDesktopRunFiles(ctx, time.Hour, 10); err != nil || len(lost) != 1 || lost[0] != want {
		t.Fatalf("lost = %+v, %v; want %+v", lost, err, want)
	}
	if err := s.MarkSandboxDesktopRunFilesDeleted(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if lost, err := s.LostSandboxDesktopRunFiles(ctx, time.Hour, 10); err != nil || len(lost) != 0 {
		t.Fatalf("lost again: %v, %v", lost, err)
	}

	// An agentd from before the amendment answers the held run's step again
	// and hands it to the model: no model takes it, and the sweep ends it.
	sess, c = start(req)
	finish(c, good)
	exec(`UPDATE sandbox_desktop_runs SET state='thinking' WHERE id=$1::uuid`, c.ID)
	if _, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute); err != nil || found {
		t.Fatalf("a model claimed a run that ended: %v, %v", found, err)
	}
	if n, err := s.FailSandboxDesktopRunsOfEndedSessions(ctx); err != nil || n != 1 || get(sess, c.ID).State != api.SandboxDesktopRunSucceeded {
		t.Fatalf("sweep = %d, %v", n, err)
	}

	// A run without files, and one whose desktop is gone, end at once.
	plain := req
	plain.FilesMode = ""
	sess, c = start(plain)
	finish(c, good)
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunSucceeded || !said(run) {
		t.Fatalf("without files = %+v", run)
	}
	sess, c = start(req)
	exec(`UPDATE sandbox_sessions SET state='failed', closed_at=now() WHERE id=$1::uuid`, sess)
	finish(c, good)
	if run := get(sess, c.ID); run.State != api.SandboxDesktopRunSucceeded || len(run.Files.Kept) != 0 {
		t.Fatalf("with its desktop gone = %+v", run)
	}
}

// adr: 20261215080439 amendment 9 — a run keeps its files' snapshot longer,
// never shorter, and only its own account's live one.
func TestRetainSandboxSnapshot(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	id, digest := "293cacae-17d5-41b7-a351-47e4a9d077cc", strings.Repeat("ab", 32)
	soon, later := time.Now().Add(time.Hour).UTC().Truncate(time.Second), time.Now().Add(48*time.Hour).UTC().Truncate(time.Second)
	snap, _, err := s.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{SnapshotID: id, AccountID: account, MaxBytes: 10, QuotaBytes: 100, ExpiresAt: soon}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RetainSandboxSnapshot(ctx, account, id, later); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Errorf("a pending snapshot = %v", err)
	}
	if err := s.CompleteSandboxSourceSnapshot(ctx, id, snap.StorageKey, 10, digest, 10); err != nil {
		t.Fatal(err)
	}
	for _, until := range []time.Time{later, soon} {
		if err := s.RetainSandboxSnapshot(ctx, account, id, until); err != nil {
			t.Fatal(err)
		}
		if got, err := s.SandboxSnapshot(ctx, account, id); err != nil || !got.ExpiresAt.Equal(later) {
			t.Errorf("kept until %v, %v; want %v", got.ExpiresAt, err, later)
		}
	}
	for name, accountID := range map[string]string{"another account": other, "no account": "x"} {
		if err := s.RetainSandboxSnapshot(ctx, accountID, id, later); !errors.Is(err, agents.ErrSnapshotUnavailable) {
			t.Errorf("%s = %v", name, err)
		}
	}
}

// adr: 20261215080439 amendment 9 — a claimed run says which files its desktop
// started with: none, unnamed ones or these.
func TestSandboxDesktopRunInputFiles(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	for _, want := range [][]string{nil, {}, {"orders.csv", "invoices"}} {
		sb, id, err := s.CreateSandboxWithRun(ctx, sandboxAdmission(agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048,
			NetworkMode: "web", DesktopResolution: "1280x800"}), api.SandboxDesktopRunRequest{Goal: "enter the orders",
			IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "m", MaxSteps: 5, InputFiles: want}, nil, "", 20)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready' WHERE id=$1::uuid`, sb.ID); err != nil {
			t.Fatal(err)
		}
		c, found, err := s.ClaimSandboxDesktopRun(ctx, time.Minute)
		if err != nil || !found || c.ID != id || !slices.Equal(c.InputFiles, want) || (c.InputFiles == nil) != (want == nil) {
			t.Errorf("claim = %#v, %v, %v; want %#v", c.InputFiles, found, err, want)
		}
	}
}

// adr: 20261215080439 amendment 13 — an account's runs of one kind across its
// sessions, newest first, in pages.
func TestListAccountSandboxRuns(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	create := func(a agents.SandboxAdmission, req api.SandboxDesktopRunRequest) string {
		t.Helper()
		req.Goal, req.IntegrationID, req.Model, req.MaxSteps = "g", "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", "m", 5
		_, id, err := s.CreateSandboxWithRun(ctx, sandboxAdmission(a), req, nil, "", 20)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	desktop := agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web", DesktopResolution: "1280x800"}
	var ids []string
	for range 3 {
		ids = append(ids, create(desktop, api.SandboxDesktopRunRequest{}))
	}
	// The runs share a creation time, so the cursor must fall back to the ID.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_desktop_runs SET created_at=now()`); err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	list := func(accountID string, f agents.SandboxRunFilter) []string {
		t.Helper()
		runs, err := s.ListAccountSandboxRuns(ctx, accountID, f)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range runs {
			got = append(got, r.ID)
		}
		return got
	}
	first, err := s.ListAccountSandboxRuns(ctx, account, agents.SandboxRunFilter{Limit: 2})
	if err != nil || len(first) != 2 || first[0].ID != ids[0] || first[1].ID != ids[1] {
		t.Fatalf("first page = %+v, %v; want %v", first, err, ids[:2])
	}
	if got := list(account, agents.SandboxRunFilter{Limit: 2, Before: first[1].Cursor()}); !slices.Equal(got, ids[2:]) {
		t.Errorf("second page = %v, want %v", got, ids[2:])
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_desktop_runs SET view='text', confirm='ask' WHERE id=$1::uuid`, ids[1]); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		account string
		f       agents.SandboxRunFilter
		want    []string
	}{
		"browser":         {account, agents.SandboxRunFilter{Kind: agents.RunKindBrowser, Limit: 9}, ids[1:2]},
		"desktop":         {account, agents.SandboxRunFilter{Kind: agents.RunKindDesktop, Limit: 9}, []string{ids[0], ids[2]}},
		"both":            {account, agents.SandboxRunFilter{Limit: 9}, ids},
		"state":           {account, agents.SandboxRunFilter{State: api.SandboxDesktopRunSucceeded, Limit: 9}, nil},
		"another account": {other, agents.SandboxRunFilter{Limit: 9}, nil},
	} {
		if got := list(c.account, c.f); !slices.Equal(got, c.want) {
			t.Errorf("%s = %v, want %v", name, got, c.want)
		}
	}
	// A page leaves out what can be large.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_desktop_runs SET answer='long', schema='{}'::jsonb, goal_reached=false, goal_problem='sold out' WHERE id=$1::uuid`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if runs, err := s.ListAccountSandboxRuns(ctx, account, agents.SandboxRunFilter{Kind: agents.RunKindBrowser, Limit: 9}); err != nil || len(runs) != 1 ||
		runs[0].Answer != nil || runs[0].Data != nil || runs[0].Schema != nil || runs[0].Goal != "g" ||
		runs[0].GoalReached == nil || *runs[0].GoalReached || runs[0].GoalProblem != "sold out" {
		t.Errorf("a listed run = %+v, %v", runs, err)
	}
	// A session linked to an app shows only to a caller who can read apps.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET requires_app_read=true`); err != nil {
		t.Fatal(err)
	}
	if got := list(account, agents.SandboxRunFilter{Limit: 9}); got != nil {
		t.Errorf("app sessions without app read = %v", got)
	}
	if got := list(account, agents.SandboxRunFilter{Limit: 9, AppRead: true}); len(got) != 3 {
		t.Errorf("app sessions with app read = %v", got)
	}
	if _, err := s.ListAccountSandboxRuns(ctx, account, agents.SandboxRunFilter{Limit: 9, Before: "x"}); !errors.Is(err, agents.ErrSandboxRunCursor) {
		t.Errorf("a bad cursor = %v", err)
	}
}
