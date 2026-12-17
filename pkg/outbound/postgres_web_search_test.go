package outbound

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentsearch"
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
