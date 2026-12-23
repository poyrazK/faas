package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresWebSearchBindingAdmissionAndAudit(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{})
	ctx := t.Context()
	daily := int64(2)
	offer, err := f.store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: f.account.ID, Name: "search-brave", Origin: "https://api.search.brave.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/res/v1/web/search"}, Enabled: true,
		CredentialSource: CredentialSourceCustomerSealed, OwnerKind: IntegrationOwnerCustomer, DailyRequestLimit: &daily,
	})
	if err != nil {
		t.Fatal(err)
	}
	runs, err := NewPostgresAgentRuns(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	run := AgentRunIdentity{AccountID: f.account.ID, RunID: uuid.NewString()}
	binding := agentsearch.Binding{Provider: agentsearch.Brave, IntegrationID: offer.ID}
	assertReady := func(want bool) SearchRevision {
		t.Helper()
		rev, err := runs.SearchBindingRevision(ctx, run, binding)
		if (want && err != nil) || (!want && !errors.Is(err, errCapabilityConfiguration)) {
			t.Fatalf("binding revision = %+v want ready %t err %v", rev, want, err)
		}
		return rev
	}
	assertReady(false)
	if err := f.store.SetOutboundCredential(ctx, run.AccountID, offer.ID, []byte("opaque test value")); err != nil {
		t.Fatal(err)
	}
	initial := assertReady(true)
	if err := f.store.SetOutboundCredential(ctx, run.AccountID, offer.ID, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	if rotated := assertReady(true); rotated.Credential == initial.Credential || rotated.Policy != initial.Policy {
		t.Fatalf("rotation must change the credential revision independently: %+v -> %+v", initial, rotated)
	}
	if err := f.store.DeleteOutboundCredential(ctx, run.AccountID, offer.ID); err != nil {
		t.Fatal(err)
	}
	assertReady(false)
	if err := f.store.SetOutboundCredential(ctx, run.AccountID, offer.ID, []byte("opaque test value")); err != nil {
		t.Fatal(err)
	}
	assertReady(true)

	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	s := f.spec()
	s.IntegrationID, s.BindingAppID = offer.ID, ""
	s.AgentRun, s.RequireDailyLimit, s.DailyRequestLimit = true, true, &daily
	// An operator removes the limit after resolution, before admission.
	if err := f.store.SetOutboundDailyRequestLimit(ctx, run.AccountID, offer.ID, nil); err != nil {
		t.Fatal(err)
	}
	assertReady(false)
	d, err := backend.Admit(ctx, s)
	if err != nil || d.Granted || d.Reason != ReasonMissingDailyLimit {
		t.Fatalf("admission with stale limit %+v err %v", d, err)
	}
	if err := f.store.SetOutboundDailyRequestLimit(ctx, run.AccountID, offer.ID, &daily); err != nil {
		t.Fatal(err)
	}
	d, err = backend.Admit(ctx, s)
	if err != nil || !d.Granted {
		t.Fatalf("admission with restored limit %+v err %v", d, err)
	}
	if err := backend.Release(ctx, offer.ID, d.LeaseID); err != nil {
		t.Fatal(err)
	}

	testSearchStaleCooldown(t, backend, offer.ID, assertReady(true).Policy, initial.Policy)

	event := WebSearchAttempt{RunID: run.RunID, IntegrationID: offer.ID, Provider: binding.Provider, DurationMS: 123, ResultCount: 2, Outcome: "ok"}
	if err := runs.RecordWebSearchAttempt(ctx, run.AccountID, event); err != nil {
		t.Fatal(err)
	}
	var data []byte
	if err := f.pool.QueryRow(ctx, `SELECT data FROM audit_log WHERE account_id=$1::uuid AND kind='agent.web_search.attempt' AND actor='outboundd' AND data->>'run_id'=$2`, run.AccountID, run.RunID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var got WebSearchAttempt
	if err := json.Unmarshal(data, &got); err != nil || got != event {
		t.Fatalf("audit event %s err %v", data, err)
	}
}

type searchPostgresStore struct {
	*fakeCapabilityStore
	pg *PostgresAgentRuns
}

func (s *searchPostgresStore) SearchBindingRevision(ctx context.Context, run AgentRunIdentity, b agentsearch.Binding) (SearchRevision, error) {
	return s.pg.SearchBindingRevision(ctx, run, b)
}

func TestPostgresWebSearchLeaseAfterLockWait(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{})
	ctx := t.Context()
	lim := int64(20)
	offer, err := f.store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: firstSearchID, AccountID: f.account.ID, Name: "search-brave", Origin: "https://api.search.brave.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/res/v1/web/search"}, Enabled: true,
		CredentialSource: CredentialSourceCustomerSealed, OwnerKind: IntegrationOwnerCustomer, DailyRequestLimit: &lim,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 20, Burst: 5, MaxInFlight: 1, RequestTimeoutMS: 500}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetOutboundCredential(ctx, f.account.ID, offer.ID, []byte("opaque-fixture")); err != nil {
		t.Fatal(err)
	}
	b, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewPostgresResolver(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := NewPostgresAgentRuns(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	run := capabilityTestRun
	run.AccountID = f.account.ID
	sent := 0
	tool, store, _ := searchFixture(t, false, func(_ *http.Request) (*http.Response, error) {
		sent++
		var active bool
		if err := f.pool.QueryRow(ctx, `select expires_at > clock_timestamp() from outbound_admission_leases where integration_id=$1`, offer.ID).Scan(&active); err != nil {
			t.Fatal(err)
		}
		d, err := b.Admit(ctx, AdmissionSpec{IntegrationID: offer.ID, AgentRun: true, RequireDailyLimit: true, RatePerSecond: 20, Burst: 5, MaxInFlight: 1, LeaseTTL: 500 * time.Millisecond, DailyRequestLimit: &lim})
		if err != nil || !active || d.Granted || d.Reason != ReasonConcurrency {
			t.Errorf("during provider dispatch: active=%v competing admission=%+v err=%v", active, d, err)
		}
		return searchReply(200, `{"web":{"results":[]}}`), nil
	})
	tool.handler.Resolver, tool.handler.Backend = r, b
	tool.runs = &searchPostgresStore{store, pg}
	// Hold the policy row for longer than the provider timeout. The lease
	// must cover the dispatch even though the transaction began before the wait.
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT id FROM outbound_integrations WHERE id=$1 FOR UPDATE", offer.ID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	unlock := make(chan error, 1)
	time.AfterFunc(time.Second, func() { unlock <- tx.Commit(ctx) })
	start := time.Now()
	reply, failed, err := tool.Call(ctx, run, []byte(`{"query":"weather"}`))
	elapsed := time.Since(start)
	if e := <-unlock; e != nil {
		t.Fatal(e)
	}
	if err != nil || failed || sent != 1 || elapsed < 500*time.Millisecond || len(store.search.attempts) != 1 || store.search.attempts[0].Outcome != "ok" {
		t.Fatalf("after lock wait %s: sends=%d err=%v failed=%t result=%s audit=%v", elapsed, sent, err, failed, reply, store.search.attempts)
	}
}

func TestPostgresWebSearchIgnoresLeasesExpiredDuringWait(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{})
	ctx := t.Context()
	limit := int64(10)
	offer, err := f.store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: firstSearchID, AccountID: f.account.ID, Name: "search-brave", Origin: "https://api.search.brave.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/res/v1/web/search"}, Enabled: true,
		CredentialSource: CredentialSourceCustomerSealed, OwnerKind: IntegrationOwnerCustomer, DailyRequestLimit: &limit,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 20, Burst: 5, MaxInFlight: 1, RequestTimeoutMS: 500},
	})
	if err != nil {
		t.Fatal(err)
	}
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	spec := AdmissionSpec{IntegrationID: offer.ID, AgentRun: true, RequireDailyLimit: true, RatePerSecond: 20, Burst: 5, MaxInFlight: 1, LeaseTTL: 500 * time.Millisecond, DailyRequestLimit: &limit}
	first, err := backend.Admit(ctx, spec)
	if err != nil || !first.Granted {
		t.Fatal(first, err)
	}
	// Hold the admission state lock until the existing lease expires. This
	// exercises the last lock wait, after the policy has already been read.
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "SELECT integration_id FROM outbound_admission_state WHERE integration_id=$1 FOR UPDATE", offer.ID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	unlock := make(chan error, 1)
	time.AfterFunc(time.Second, func() { unlock <- tx.Commit(ctx) })
	second, err := backend.Admit(ctx, spec)
	if e := <-unlock; e != nil {
		t.Fatal(e)
	}
	if err != nil || !second.Granted || !second.LeaseDeadline.After(time.Now()) {
		t.Fatalf("admission after lease expiry: %+v err=%v", second, err)
	}
	if err := backend.Release(ctx, offer.ID, second.LeaseID); err != nil {
		t.Fatal(err)
	}
}
