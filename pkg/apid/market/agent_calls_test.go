// adr: 20261224104108

package market_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apidmarket "github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// An agent calls route services only. A GET service gets its input as query
// parameters.
func TestAgentCallsByKind(t *testing.T) {
	h := newHandler(t)
	var jobs []apidmarket.Job
	h.StartJob = func(ctx context.Context, job apidmarket.Job) (string, error) {
		jobs = append(jobs, job)
		id := uuid.NewString()
		return id, job.Attach(ctx, id)
	}
	if h.InUse() {
		t.Fatal("in use before any service was listed")
	}
	if _, err := h.Store.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		market.KindRoute: `{"title":"Rates","summary":"Rates","method":"GET","path":"/rates","data_statement":"None."}`,
		market.KindMCP:   `{"title":"Docs","summary":"Docs","path":"/mcp","tools":["read"],"data_statement":"None."}`,
		market.KindAgent: `{"title":"Review","summary":"Review","skill":"review","data_statement":"None."}`,
	} {
		p, err := h.Store.Publish(t.Context(), marketstore.Publication{AccountID: seller, App: "docs", Name: name, Kind: name, Content: []byte(content),
			Price: market.Price{Model: market.PerCall, Millicents: 1000}}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.Store.Subscribe(t.Context(), p.ListingID, buyer, org, "", 10_000); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Store.GrantCredit(t.Context(), uuid.NewString(), buyer, "", "test", 10_000); err != nil {
		t.Fatal(err)
	}
	// An app without an organization buys for its owner's personal one.
	agent := apidmarket.Buyer{AccountID: buyer}
	refusal := func(service, input string) string {
		t.Helper()
		_, _, err := h.AgentCall(t.Context(), agent, uuid.NewString(), service, json.RawMessage(input))
		var refused *apidmarket.Refused
		if !errors.As(err, &refused) {
			t.Fatalf("%s %s: %v", service, input, err)
		}
		return refused.Reason
	}
	if got := refusal("acme/agent", ""); !strings.Contains(got, `gregale_handoff: agent "docs", skill "review"`) {
		t.Error(got)
	}
	if got := refusal("acme/mcp", ""); !strings.Contains(got, "cannot call yet") {
		t.Error(got)
	}
	for _, input := range []string{`[1]`, `{"a":{"b":1}}`, `{"a":null}`} {
		if got := refusal("acme/route", input); !strings.Contains(got, "GET") {
			t.Error(got)
		}
	}
	if len(jobs) != 0 {
		t.Fatalf("%d refused calls started", len(jobs))
	}
	call, _, err := h.AgentCall(t.Context(), agent, uuid.NewString(), "acme/route", json.RawMessage(`{"from":"EUR & USD","days":3,"live":true}`))
	if err != nil || call.State != "running" || len(jobs) != 1 {
		t.Fatalf("%+v, %v", call, err)
	}
	if got := jobs[0]; got.Path != "/rates?days=3&from=EUR+%26+USD&live=true" || got.Payload != nil || got.Method != "GET" {
		t.Fatalf("%+v", got)
	}
	if b, err := h.Store.Balance(t.Context(), buyer); err != nil || b.Reserved != 1000 {
		t.Fatalf("%+v, %v", b, err)
	}
	if h.Sweep(t.Context()); !h.InUse() {
		t.Fatal("a listed service does not show")
	}
	h.Released = func(context.Context, string) bool { return false }
	if got := refusal("acme/route", ""); !strings.Contains(got, "not available") {
		t.Error(got)
	}
}
