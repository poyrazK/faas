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

// An MCP service published without its tools' definitions takes no calls. A GET service gets its input as query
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
	agent := apidmarket.Buyer{AccountID: buyer, OrgID: org}
	refusal := func(service, input string) string {
		t.Helper()
		_, _, err := h.AgentCall(t.Context(), agent, uuid.NewString(), service, "", json.RawMessage(input))
		var refused *apidmarket.Refused
		if !errors.As(err, &refused) {
			t.Fatalf("%s %s: %v", service, input, err)
		}
		return refused.Reason
	}
	if got := refusal("acme/mcp", ""); !strings.Contains(got, "as tool") {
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
	call, _, err := h.AgentCall(t.Context(), agent, uuid.NewString(), "acme/route", "", json.RawMessage(`{"from":"EUR & USD","days":3,"live":true}`))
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

// A retried call whose job was never stored starts it, or frees its money. A
// job that was stored runs, even if storing it reported an error.
func TestAgentCallRetries(t *testing.T) {
	h, pool := newHandlerDB(t)
	if _, err := h.Store.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	p, err := h.Store.Publish(t.Context(), marketstore.Publication{AccountID: seller, App: "docs", Name: "rates", Kind: market.KindRoute,
		Content: []byte(`{"title":"Rates","summary":"Rates","method":"POST","path":"/rates","data_statement":"None."}`),
		Price:   market.Price{Model: market.PerCall, Millicents: 1000}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.Subscribe(t.Context(), p.ListingID, buyer, org, "", 10_000); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.GrantCredit(t.Context(), uuid.NewString(), buyer, "", "test", 10_000); err != nil {
		t.Fatal(err)
	}
	b := apidmarket.Buyer{AccountID: buyer, OrgID: org}
	reserved := func(want int64) {
		t.Helper()
		if got, err := h.Store.Balance(t.Context(), buyer); err != nil || got.Reserved != want {
			t.Fatalf("%+v, want %d reserved (%v)", got, want, err)
		}
	}
	reserve := func() string {
		t.Helper()
		id, now := uuid.NewString(), time.Now()
		terms, err := h.Store.Terms(t.Context(), org, p.ListingID, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Store.Reserve(t.Context(), id, terms, "", now, time.Hour); err != nil {
			t.Fatal(err)
		}
		reserved(1000)
		return id
	}
	// The host stopped after it reserved, and now the queue is full.
	id := reserve()
	busy := &apidmarket.Refused{Reason: "busy"}
	h.StartJob = func(context.Context, apidmarket.Job) (string, error) { return "", busy }
	if _, _, err := h.AgentCall(t.Context(), b, id, "acme/rates", "", nil); !errors.Is(err, busy) {
		t.Fatalf("a call that never started: %v", err)
	}
	reserved(0)
	// The job was stored, but the answer to storing it was lost.
	id = reserve()
	h.StartJob = func(ctx context.Context, job apidmarket.Job) (string, error) {
		inv := uuid.NewString()
		if err := job.Attach(ctx, inv); err != nil {
			return "", err
		}
		if _, err := pool.Exec(ctx, `INSERT INTO invocations (id,state) VALUES ($1,'pending')`, inv); err != nil {
			return "", err
		}
		return "", errors.New("connection lost")
	}
	if c, _, err := h.AgentCall(t.Context(), b, id, "acme/rates", "", nil); err != nil || c.State != "running" {
		t.Fatalf("a stored job: %+v %v", c, err)
	}
	reserved(1000)
	if _, err := h.Store.Settle(t.Context(), id, marketstore.Result{Outcome: market.Platform}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.StartJob = func(context.Context, apidmarket.Job) (string, error) { return "", busy }
	// As before, but the service was withdrawn meanwhile.
	id = reserve()
	if err := h.Store.Unpublish(t.Context(), seller, "rates"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AgentCall(t.Context(), b, id, "acme/rates", "", nil); err == nil {
		t.Fatal("called a withdrawn service")
	}
	reserved(0)
}
