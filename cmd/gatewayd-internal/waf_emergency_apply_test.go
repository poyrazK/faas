package main

import (
	"context"
	"encoding/json"
	"errors"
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
// it cannot compile runs the version before it if that compiles (never an
// older one, which an operator may have replaced on purpose), and its
// failed receipt names the version it runs; with in-path checks disabled it
// reports every version failed, running none.
func TestWAFEmergencyApplier(t *testing.T) {
	good := wafEmergencyValue(t, `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1"`)
	bad := wafEmergencyValue(t, `SecRule ARGS "@rx (" "id:10001,phase:1"`)
	revs := wafEmergencyRevisions{{Version: 5, NewValue: bad}, {Version: 4, NewValue: good}, {Version: 3, NewValue: good}}
	ctx := context.Background()

	rules := edgewaf.NewEmergencyRules(nil)
	a := &wafEmergencyApplier{rules: rules, revisions: revs, log: discardLogger()}
	err := a.apply(ctx, bad, 5)
	if running, ok := receiptRunning(err); !ok || running != 4 {
		t.Fatalf("restart on a bad value: err = %v, want a receipt naming v4", err)
	}
	if v, _ := rules.Running(); v != 4 {
		t.Fatalf("running v%d, want v4", v)
	}
	if err := a.apply(ctx, good, 6); err != nil {
		t.Fatal(err)
	}
	// A running gateway keeps its set and names it.
	if running, ok := receiptRunning(a.apply(ctx, bad, 7)); !ok || running != 6 {
		t.Fatalf("bad v7 on a running gateway names v%d, want v6", running)
	}

	// v2 does not compile and v1 is older than the version before: run none.
	none := &wafEmergencyApplier{rules: edgewaf.NewEmergencyRules(nil), revisions: wafEmergencyRevisions{{Version: 3, NewValue: bad}, {Version: 2, NewValue: bad}, {Version: 1, NewValue: good}}, log: discardLogger()}
	if running, ok := receiptRunning(none.apply(ctx, bad, 3)); !ok || running != 0 {
		t.Fatalf("version before does not compile: names v%d, want v0", running)
	}

	off := &wafEmergencyApplier{rules: edgewaf.NewEmergencyRules(nil), disabled: true, log: discardLogger()}
	err = off.apply(ctx, good, 2)
	if running, ok := receiptRunning(err); !ok || running != 0 || !strings.Contains(err.Error(), "FAAS_EDGE_WAF_INLINE_DISABLED") {
		t.Fatalf("disabled gateway: err = %v, want a failed receipt running v0", err)
	}
	if _, loaded := off.rules.Running(); loaded {
		t.Error("disabled gateway loaded rules")
	}
}

// countingRevisions counts how often the fallback lists revisions.
type countingRevisions struct {
	wafEmergencyRevisions
	calls int
}

func (c *countingRevisions) ListRuntimeConfigRevisions(ctx context.Context, key string, scope state.RuntimeConfigScope, scopeID string, limit int) ([]state.RuntimeConfigRevision, error) {
	c.calls++
	return c.wafEmergencyRevisions.ListRuntimeConfigRevisions(ctx, key, scope, scopeID, limit)
}

// adr: 20261202210153 — the watcher retries a failed version every
// interval; the applier answers from the last failure instead of compiling
// it and listing revisions again. A null version (rules cleared) is a valid
// fallback, never skipped for an older set with rules.
func TestWAFEmergencyApplierRetriesAndNull(t *testing.T) {
	ctx := context.Background()
	good := wafEmergencyValue(t, `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1"`)
	bad := wafEmergencyValue(t, `SecRule ARGS "@rx (" "id:10001,phase:1"`)
	revs := &countingRevisions{wafEmergencyRevisions: wafEmergencyRevisions{{Version: 5, NewValue: bad}, {Version: 4, NewValue: json.RawMessage("null")}, {Version: 3, NewValue: good}}}
	a := &wafEmergencyApplier{rules: edgewaf.NewEmergencyRules(nil), revisions: revs, log: discardLogger()}
	for range 3 {
		if running, ok := receiptRunning(a.apply(ctx, bad, 5)); !ok || running != 4 {
			t.Fatalf("names v%d, want v4 (the null version)", running)
		}
	}
	if revs.calls != 1 {
		t.Errorf("listed revisions %d times, want once", revs.calls)
	}
	if v, _ := a.rules.Running(); v != 4 {
		t.Errorf("running v%d, want v4", v)
	}
	if err := a.apply(ctx, good, 6); err != nil {
		t.Fatal(err)
	}
}

// flakyRevisions fails its first listing, as a database blip at startup.
type flakyRevisions struct {
	wafEmergencyRevisions
	calls int
}

func (f *flakyRevisions) ListRuntimeConfigRevisions(ctx context.Context, key string, scope state.RuntimeConfigScope, scopeID string, limit int) ([]state.RuntimeConfigRevision, error) {
	f.calls++
	if f.calls == 1 {
		return nil, errors.New("connection reset")
	}
	return f.wafEmergencyRevisions.ListRuntimeConfigRevisions(ctx, key, scope, scopeID, limit)
}

// adr: 20261202210153 — a restarted gateway whose fallback could not list
// revisions does not cache the failure: the next retry falls back.
func TestWAFEmergencyApplierRetriesFallbackUntilLoaded(t *testing.T) {
	ctx := context.Background()
	good := wafEmergencyValue(t, `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1"`)
	bad := wafEmergencyValue(t, `SecRule ARGS "@rx (" "id:10001,phase:1"`)
	revs := &flakyRevisions{wafEmergencyRevisions: wafEmergencyRevisions{{Version: 9, NewValue: bad}, {Version: 8, NewValue: good}}}
	a := &wafEmergencyApplier{rules: edgewaf.NewEmergencyRules(nil), revisions: revs, log: discardLogger()}
	if running, _ := receiptRunning(a.apply(ctx, bad, 9)); running != 0 {
		t.Fatalf("first apply names v%d, want v0 (listing failed)", running)
	}
	if running, _ := receiptRunning(a.apply(ctx, bad, 9)); running != 8 {
		t.Fatalf("retry names v%d, want v8", running)
	}
}

func receiptRunning(err error) (int64, bool) {
	if err == nil {
		return 0, false
	}
	return api.EdgeWAFEmergencyReceiptRunning(err.Error())
}
