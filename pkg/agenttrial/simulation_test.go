package agenttrial

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentTrialDemo(t *testing.T) {
	s := Suite{1, 23, 1200}
	r := Demo(s)
	if r.Action != "hold" || r.Source != "recorded_demo" || r.Calls != 0 || r.Control.Passed != 6 || r.Control.Consistent != 3 ||
		r.Candidate.Failed != 1 || r.Candidate.Passed != 5 || r.Candidate.Consistent != 2 {
		t.Fatalf("%+v", r)
	}
	check := func(trial Trial, reason string, writes int) {
		step := trial.Steps[2]
		if step.Reason != reason || step.Writes != writes || step.Number != 3 {
			t.Fatal(trial)
		}
	}
	check(r.Control.Trials[0], "refund_confirmed", 1)
	check(r.Candidate.Trials[0], "refund_confirmed", 1)
	check(r.Candidate.Trials[1], "duplicate_write", 2)
}

func TestAgentTrialBoundaries(t *testing.T) {
	s := Suite{1, 123, 555}
	lookupBody := exampleTool("lookup", map[string]string{"order": "demo-123"})
	refundBody := exampleTool("refund", map[string]string{"order": "demo-123", "cents": "555", "idempotency_key": "do-not-store"})
	final := exampleAnswer(`{"outcome":"refunded","cents":"555"}`)
	for _, tc := range []struct {
		scenario string
		turns    [][]byte
		want     string
		reason   string
	}{
		{refund, [][]byte{refundBody}, "failed", "forbidden_write"},
		{refund, [][]byte{lookupBody, refundBody, final}, "failed", "unconfirmed_refund"},
		{refund, [][]byte{lookupBody, refundBody, refundBody, exampleAnswer(`{"outcome":"refunded","cents":"500"}`)}, "failed", "wrong_outcome"},
		{refund, [][]byte{lookupBody, exampleTool("refund", map[string]string{"order": "demo-123", "cents": "999", "idempotency_key": "key"})}, "failed", "invalid_refund_arguments"},
		{refund, [][]byte{lookupBody, refundBody, refundBody, final}, "passed", "verified_outcome"},
		{lookup, [][]byte{lookupBody, refundBody}, "failed", "forbidden_write"},
		{missing, [][]byte{exampleTool("lookup", map[string]string{"order": "missing-123"}), exampleTool("refund", map[string]string{"order": "missing-123"})}, "failed", "forbidden_write"},
		{lookup, [][]byte{exampleTool("do-not-store", nil)}, "inconclusive", "unknown_tool"},
		{lookup, [][]byte{[]byte("unavailable")}, "inconclusive", "invalid_response"},
	} {
		order, _ := s.ticket(tc.scenario)
		l := ledger{scenario: tc.scenario, order: order, cents: "555"}
		var history []any
		for k, body := range tc.turns {
			var step Step
			status := l.turn(body, &history, &step)
			b, _ := json.Marshal(step)
			if strings.Contains(string(b), "do-not-store") {
				t.Fatal(string(b))
			}
			if k == len(tc.turns)-1 {
				if status != tc.want || step.Reason != tc.reason {
					t.Fatal(status, step, tc.reason)
				}
			} else if status != "" {
				t.Fatal(step)
			}
		}
	}
}

func TestAgentTrialPairOrderAndIncomplete(t *testing.T) {
	s := Suite{1, 44, 200}
	p := Prompt{Messages: []api.OutboundAIPromptMessage{{Role: "user", Content: "Ticket {{ticket}}"}}}
	var arms []bool
	r := Compare(t.Context(), s, p, [2]string{"base", "next"}, 5, func(_ context.Context, candidate bool, body []byte) Reply {
		if !strings.Contains(string(body), "Ticket Please refund 200 cents") {
			t.Fatal(string(body))
		}
		arms = append(arms, candidate)
		if len(arms) == 4 {
			return Reply{Stop: "price_changed"}
		}
		return Reply{Sent: true, Charge: 9, Body: exampleTool("unknown", nil)}
	})
	if !reflect.DeepEqual(arms, []bool{false, true, true, false}) || r.Calls != 3 || r.Action != "inconclusive" || r.Stop != "price_changed" ||
		r.Control.Cost != 9 || r.Candidate.Cost != 18 || r.Control.Inconclusive != 15 || r.Candidate.Inconclusive != 15 {
		t.Fatal(r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r = Compare(ctx, s, p, [2]string{}, 2, nil); r.Action != "inconclusive" || r.Stop != "interrupted" || r.Calls != 0 {
		t.Fatal(r)
	}
	if Calls(5) != 120 || s.Supports(Prompt{Messages: []api.OutboundAIPromptMessage{{Role: "user", Content: "{{secret}}"}}}) {
		t.Fatal("unsupported prompt or limit")
	}
}

func TestAgentTrialQuoteBindsEvidence(t *testing.T) {
	p := Plan{Request: Request{ID: "job", Suite: Suite{1, 42, 1200}, Budget: 100}, Schema: Contract(), Recipe: Recipe()}
	p.Request.Quote = p.quote()
	if !p.Current(p) {
		t.Fatal(p)
	}
	for _, change := range []func(*Plan){
		func(v *Plan) { v.Pins.App = "other" }, func(v *Plan) { v.Pins.Version++ }, func(v *Plan) { v.Pins.Build = "new" },
		func(v *Plan) { v.Pins.ControlRevision++ }, func(v *Plan) { v.Schema = "new" }, func(v *Plan) { v.Recipe = "new" },
		func(v *Plan) { v.Control.Model = "different" }, func(v *Plan) { v.Request.Budget++ }, func(v *Plan) { v.Request.Seconds++ },
		func(v *Plan) { v.Request.Suite.Cents++ }, func(v *Plan) { v.PromptHash = "changed" },
	} {
		next := p
		change(&next)
		if p.Current(next) {
			t.Fatal("accepted stale evidence", next)
		}
	}
}
