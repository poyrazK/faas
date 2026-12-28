// adr: 20261224104108

package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/state"
)

// An agent's paid call becomes one job on the publisher's app, tied to its
// call before it is stored.
func TestStartMarketJob(t *testing.T) {
	e, _ := apidserver.NewTestServerWithCapturingNotifier(t, api.PlanHobby)
	srv, acct, store := *e.S(), *e.Acct(), *(*e.S()).Store()
	ctx := t.Context()
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "docs", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: state.DefaultEnvScope, Kind: state.DeploymentKindImage})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	callID := uuid.NewString()
	var attached []string
	job := market.Job{CallID: callID, AppID: app.ID, AccountID: acct.ID, Method: "POST", Path: "/extract", Payload: []byte(`{"url":"https://example.com"}`),
		Headers: map[string]string{"Content-Type": "application/json", api.MarketCallHeader: callID}, Deadline: time.Now().Add(api.MarketAgentCallDeadline),
		Attach: func(ctx context.Context, id string) error {
			if _, err := store.InvocationByID(ctx, id); len(attached) == 0 && !errors.Is(err, state.ErrNotFound) {
				t.Errorf("the job was stored before its call knew it: %v", err)
			}
			attached = append(attached, id)
			return nil
		}}
	id, err := srv.StartMarketJob(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	row, err := store.InvocationByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var headers map[string]string
	if err := json.Unmarshal(row.Headers, &headers); err != nil || headers[api.MarketCallHeader] != callID {
		t.Fatalf("headers %s, %v", row.Headers, err)
	}
	if row.AppID != app.ID || row.Path != "/extract" || row.DeadlineAt == nil || len(attached) != 1 || attached[0] != id {
		t.Fatalf("%+v, attached %v", row, attached)
	}
	var policy api.RetryPolicyDTO
	if err := json.Unmarshal(row.RetryPolicyJSON, &policy); err != nil || policy.MaxAttempts != 1 {
		t.Fatalf("policy %s, %v", row.RetryPolicyJSON, err)
	}
	// A retried tool call, with a later deadline, finds the same job.
	job.Deadline = job.Deadline.Add(time.Minute)
	if again, err := srv.StartMarketJob(ctx, job); err != nil || again != id {
		t.Fatalf("retry started %s, want %s (%v)", again, id, err)
	}
	if b, err := srv.MarketBuyer(ctx, acct, app.ID); err != nil || b.AccountID != acct.ID || b.OrgID != app.OrgID {
		t.Fatalf("%+v, %v", b, err)
	}
	var refused *market.Refused
	if _, err := srv.MarketBuyer(ctx, state.Account{ID: uuid.NewString()}, app.ID); !errors.As(err, &refused) {
		t.Fatalf("another account's app: %v", err)
	}
}
