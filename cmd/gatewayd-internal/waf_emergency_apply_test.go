package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgewaf"
	"github.com/onebox-faas/faas/pkg/state"
)

type wafEmergencyRevisions []state.RuntimeConfigRevision

func (r wafEmergencyRevisions) ListRuntimeConfigRevisions(context.Context, string, state.RuntimeConfigScope, string, int) ([]state.RuntimeConfigRevision, error) {
	return r, nil
}

func wafEmergencyValue(t *testing.T, rule string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{{
		ID: "GM-0001", Title: "t", Reference: "CVE-2021-44228", Mode: api.EdgeWAFEmergencyModeBlock, Rule: rule,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// adr: 20261202210153 decision 4 — a gateway that starts with a stored value
// it cannot compile runs the newest earlier version that compiles, and its
// failed receipt names the version it runs; with in-path checks disabled it
// reports every version failed, running none.
func TestWAFEmergencyApplier(t *testing.T) {
	good := wafEmergencyValue(t, `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1"`)
	bad := wafEmergencyValue(t, `SecRule ARGS "@rx (" "id:10001,phase:1"`)
	revs := wafEmergencyRevisions{{Version: 5, NewValue: bad}, {Version: 4, NewValue: bad}, {Version: 3, NewValue: good}}
	ctx := context.Background()

	rules := edgewaf.NewEmergencyRules(nil)
	a := wafEmergencyApplier{rules: rules, revisions: revs, log: discardLogger()}
	err := a.apply(ctx, bad, 5)
	if running, ok := receiptRunning(err); !ok || running != 3 {
		t.Fatalf("restart on a bad value: err = %v, want a receipt naming v3", err)
	}
	if v, _ := rules.Running(); v != 3 {
		t.Fatalf("running v%d, want v3", v)
	}
	if err := a.apply(ctx, good, 6); err != nil {
		t.Fatal(err)
	}
	// A running gateway keeps its set and names it.
	if running, ok := receiptRunning(a.apply(ctx, bad, 7)); !ok || running != 6 {
		t.Fatalf("bad v7 on a running gateway names v%d, want v6", running)
	}

	none := wafEmergencyApplier{rules: edgewaf.NewEmergencyRules(nil), revisions: wafEmergencyRevisions{{Version: 1, NewValue: bad}}, log: discardLogger()}
	if running, ok := receiptRunning(none.apply(ctx, bad, 2)); !ok || running != 0 {
		t.Fatalf("no earlier version compiles: names v%d, want v0", running)
	}

	off := wafEmergencyApplier{rules: edgewaf.NewEmergencyRules(nil), disabled: true, log: discardLogger()}
	err = off.apply(ctx, good, 2)
	if running, ok := receiptRunning(err); !ok || running != 0 || !strings.Contains(err.Error(), "FAAS_EDGE_WAF_INLINE_DISABLED") {
		t.Fatalf("disabled gateway: err = %v, want a failed receipt running v0", err)
	}
	if _, loaded := off.rules.Running(); loaded {
		t.Error("disabled gateway loaded rules")
	}
}

func receiptRunning(err error) (int64, bool) {
	if err == nil {
		return 0, false
	}
	return api.EdgeWAFEmergencyReceiptRunning(err.Error())
}
