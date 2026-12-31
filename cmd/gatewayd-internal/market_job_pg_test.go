// adr: 20261224104108

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// A paid job from its delivery to its charge, through the stored row that the
// scheduler ends: only a real answer is paid for, and a buyer reads why any
// other call failed.
func TestMarketJobFromDeliveryToCharge(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store, shop, ctx := state.NewPgStore(pool), marketstore.New(pool), t.Context()
	account := func(name string) state.Account {
		t.Helper()
		a, err := store.CreateAccount(ctx, name+"@test.local", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	seller, buyer := account("market-seller"), account("market-buyer")
	app, err := store.CreateApp(ctx, state.App{AccountID: seller.ID, Slug: "market-docs", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: state.DefaultEnvScope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:market"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	org, err := shop.PersonalOrg(ctx, buyer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shop.CreatePublisher(ctx, seller.ID, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := shop.GrantCredit(ctx, uuid.NewString(), buyer.ID, "", "test", 100_000); err != nil {
		t.Fatal(err)
	}
	terms := map[string]marketstore.Terms{}
	for kind, content := range map[string]string{market.KindMCP: `{"title":"T","tools":["read"],"path":"/mcp"}`, market.KindRoute: `{"title":"R","method":"POST","path":"/r"}`} {
		p, err := shop.Publish(ctx, marketstore.Publication{AccountID: seller.ID, App: app.Slug, Name: kind + "-service", Kind: kind, Content: []byte(content),
			Price: market.Price{Model: market.PerCall, Millicents: 1000}}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := shop.Subscribe(ctx, p.ListingID, buyer.ID, org, "", 100_000); err != nil {
			t.Fatal(err)
		}
		if terms[kind], err = shop.Terms(ctx, org, p.ListingID, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	const toolError = `{"content":[{"type":"text","text":"url must be https"}],"isError":true}`
	for name, tc := range map[string]struct {
		kind, body string
		status     int
		paid       bool
		reads      string
		oldGateway bool
	}{
		"tool result":               {market.KindMCP, `{"id":"c","result":{"content":[]}}`, 200, true, `{"content":[]}`, false},
		"tool error":                {market.KindMCP, `{"id":"c","result":` + toolError + `}`, 200, false, "url must be https", false},
		"tool redirect":             {market.KindMCP, "", 307, false, "redirect (HTTP 307)", false},
		"tool error, old gateway":   {market.KindMCP, `{"id":"c","result":` + toolError + `}`, 200, false, "url must be https", true},
		"route result":              {market.KindRoute, `{"ok":true}`, 200, true, `"ok"`, false},
		"route result, old gateway": {market.KindRoute, `{"ok":true}`, 200, true, `"ok"`, true},
		"route refusal":             {market.KindRoute, `{"error":"text is empty"}`, 400, false, "text is empty", false},
		"route redirect":            {market.KindRoute, "", 303, false, "redirect (HTTP 303)", false},
	} {
		t.Run(name, func(t *testing.T) {
			callID, tool := uuid.NewString(), map[string]string{market.KindMCP: "read"}[tc.kind]
			if err := shop.Reserve(ctx, callID, terms[tc.kind], tool, time.Now(), time.Hour); err != nil {
				t.Fatal(err)
			}
			job, err := gateway.EnqueueAsyncRoute(ctx, store, gateway.AsyncRouteRequest{AppID: app.ID, AccountID: seller.ID, Scope: state.DefaultEnvScope,
				Method: http.MethodPost, Path: "/x", Payload: []byte(`{"id":"c"}`), IdempotencyKey: "market-call:" + callID,
				Headers: map[string]string{api.MarketCallHeader: callID, api.MarketSubscriptionHeader: terms[tc.kind].SubscriptionID},
				BeforeStore: func(ctx context.Context, id string) error {
					return shop.AttachJob(ctx, callID, id, time.Now().Add(time.Hour))
				}})
			if err != nil {
				t.Fatal(err)
			}
			inv, err := store.ClaimInvocation(ctx, job.ID, "", 60)
			if err != nil {
				t.Fatal(err)
			}
			result, failed := json.RawMessage(tc.body), false
			if !tc.oldGateway {
				a := &synthAdapter{store: store, marketJobs: shop, log: discardLogger(), forward: func(gateway.Target) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(tc.body))
					})
				}}
				out, _, _, err := a.forwardInvocationWithStatusAndBody(ctx, gateway.Target{InstanceID: "i", NodeID: "n"}, inv, state.InvocationVersion{}, true)
				if err != nil {
					t.Fatal(err)
				}
				result, failed = out.Result, out.State == state.InvocationFailed
			}
			if failed {
				err = store.FailInvocation(ctx, inv.ID, "invoke: the app answered", 0, 0, state.WithInvocationClaim(inv))
			} else {
				err = store.CompleteInvocation(ctx, inv.ID, result)
			}
			if err != nil {
				t.Fatal(err)
			}
			call, err := shop.Call(ctx, org, callID, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			read := string(call.Refusal)
			if tc.paid {
				read = string(call.Result)
			}
			if call.Running || (call.ChargedMillicents == 1000) != tc.paid || !strings.Contains(read, tc.reads) {
				t.Fatalf("charged %d, outcome %s, the buyer reads %q", call.ChargedMillicents, call.Outcome, read)
			}
		})
	}
}
