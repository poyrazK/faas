package agentcheck

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/behaviorcompare"
)

func TestReplay(t *testing.T) {
	load := func(path string, dst any) {
		t.Helper()
		data, err := os.ReadFile("../../examples/ai-agent-check/" + path + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(data, dst); err != nil {
			t.Fatal(err)
		}
	}
	var suite Suite
	load("fixture", &suite)
	for _, tc := range []struct {
		name, status, reason string
		step, writes         int
		edit                 func([]Trace)
	}{
		{"retry", "passed", "", 4, 1, func([]Trace) {}},
		{"duplicate", "failed", "duplicate_write", 3, 2, func(tr []Trace) { load("duplicate", &tr) }},
		{"timeout", "failed", "unconfirmed_success", 3, 1, func(tr []Trace) { tr[0].Steps = tr[0].Steps[:2] }},
		{"missing", "inconclusive", "missing_tool_fixture", 2, 0, func(tr []Trace) { tr[0].Steps[1].Tool = "unmodeled" }},
		{"amount", "failed", "write_arguments", 2, 0, func(tr []Trace) { tr[0].Steps[1].Arguments["cents"] = "9999" }},
		{"order", "failed", "unexpected_write", 1, 0, func(tr []Trace) { tr[0].Steps = tr[0].Steps[1:] }},
		{"budget", "failed", "step_budget", 5, 1, func(tr []Trace) { tr[0].Steps = append(tr[0].Steps, tr[0].Steps[0], tr[0].Steps[0]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var traces []Trace
			load("traces", &traces)
			tc.edit(traces)
			r, err := Replay(suite, traces)
			if err != nil || r.Status != tc.status || r.Results[0].Step != tc.step || r.Results[0].Reason != tc.reason || r.Results[0].Writes != tc.writes {
				t.Fatal(r, err)
			}
			data, _ := json.Marshal(r)
			if strings.Contains(string(data), "refund_demo") {
				t.Fatal("raw arguments exposed")
			}
		})
	}
	var tr []Trace
	load("traces", &tr)
	tr[1].Outcome = "resolved"
	if r, _ := Replay(suite, tr); r.Status != "failed" {
		t.Fatal("escalation ignored")
	}
	if r, _ := Replay(suite, tr[:1]); r.Status != "inconclusive" {
		t.Fatal("missing case")
	}
	tr[1].ID = tr[0].ID
	if _, err := Replay(suite, tr); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestSignedRehearsal(t *testing.T) {
	now := time.Now().UTC()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	policy := Policy{PublicKey: pub, Digests: Digests{strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)}}
	pins := Pins{Account: "account", App: "app", Commit: strings.Repeat("a", 40), Build: "build", Deployment: "d", Task: "support", Success: "resolution", Control: "old", Candidate: "new", ControlRevision: 100, CandidateRevision: 200, Prompt: "p", Version: 1}
	b := &behaviorcompare.Evidence{Version: 1, Status: "complete", Provenance: behaviorcompare.Provenance, ContractSHA256: policy.Contract, FixtureSHA256: policy.Fixture,
		Specs: []behaviorcompare.Spec{{Key: "agent.check", Kind: "application"}}, Observations: Report{Status: "passed"}.Document().Observations}
	a := trial{Status: "passed", Engine: "simulated", Behavior: b}
	r := rehearsal{Version: 1, ID: "demo", Status: "passed", Finished: now, Recipe: policy.Recipe, Baseline: revision{strings.Repeat("b", 40)}, Candidate: revision{pins.Commit}, BaseRuns: []trial{a}, CandidateRuns: []trial{a}}
	sign := func() (string, error) { raw, _ := json.Marshal(r); return Sign(raw, pins, priv.Seed(), now) }
	token, err := sign()
	if err != nil {
		t.Fatal(err)
	}
	if verified, err := Verify(token, policy, pins, now, LaunchAge); err != nil || verified.Run != "demo" {
		t.Fatal(verified, err)
	}
	for _, tc := range []struct {
		change func(*Pins)
		want   error
	}{
		{func(p *Pins) { p.App = "other" }, ErrScope},
		{func(p *Pins) { p.Success = "other" }, ErrScope},
		{func(p *Pins) { p.Build = "other" }, ErrBuild},
		{func(p *Pins) { p.Commit = strings.Repeat("b", 40) }, ErrBuild},
		{func(p *Pins) { p.Version++ }, ErrPrompt},
		{func(p *Pins) { p.CandidateRevision++ }, ErrRoutes},
		{func(p *Pins) { p.Control = "other" }, ErrRoutes},
	} {
		p := pins
		tc.change(&p)
		if _, err := Verify(token, policy, p, now, LaunchAge); !errors.Is(err, tc.want) {
			t.Fatal(tc.want, err)
		}
	}
	if _, err := Verify(token, policy, pins, now.Add(25*time.Hour), LaunchAge); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	if _, err := Verify(token+"A", policy, pins, now, LaunchAge); err == nil {
		t.Fatal("modified receipt accepted")
	}
	if _, err := Verify(token, Policy{}, pins, now, LaunchAge); !errors.Is(err, ErrReceipt) {
		t.Fatal(err)
	}
	policy.Contract = strings.Repeat("d", 64)
	if _, err := Verify(token, policy, pins, now, LaunchAge); !errors.Is(err, ErrSuite) {
		t.Fatal(err)
	}
	r.Candidate.Commit = r.Baseline.Commit
	if _, err = sign(); !errors.Is(err, ErrBuild) {
		t.Fatal(err)
	}
	r.Candidate.Commit = pins.Commit
	r.CandidateRuns[0].Cleanup = "failed"
	if _, err = sign(); err == nil {
		t.Fatal("cleanup failure signed")
	}
	r.CandidateRuns[0].Cleanup = ""
	b.Observations = Report{Status: "failed"}.Document().Observations
	if _, err = sign(); err == nil {
		t.Fatal("matching failures signed")
	}
}
