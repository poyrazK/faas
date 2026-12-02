package edgerules

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// wafBlockRaceStore runs edit once, right after the first read of a rule:
// another writer's change landing between the switch's read and its write.
type wafBlockRaceStore struct {
	MemStore *state.MemStore
	once     sync.Once
	edit     func()
}

func (s *wafBlockRaceStore) GetEdgeRuleByID(ctx context.Context, id string) (state.EdgeRule, error) {
	row, err := s.MemStore.GetEdgeRuleByID(ctx, id)
	s.once.Do(s.edit)
	return row, err
}

type wafBlockHost struct {
	attackModeHost
	store state.Store
}

func (h wafBlockHost) Store() state.Store { return h.store }

// adr: 20261020105000 — amendment 2: "Switch to block" changes only the mode
// and paranoia level, refuses a log-mode rule, and refuses rather than
// overwrites an exclusion added after it read the rule.
func TestSwitchWAFToBlock(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	acct, err := mem.CreateAccount(ctx, "waf-block@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "waf-block", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	session := authmw.WithPrincipal(ctx, acct, nil, nil)
	newRule := func(mode string) state.EdgeRule {
		t.Helper()
		row, err := mem.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{AccountID: acct.ID, AppID: app.ID, MatchHost: api.EdgeRuleAppHosts, MatchPath: "/**",
			Enabled: true, Kind: state.EdgeRuleKindWAF, Mode: mode, Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindWAF, WAF: &state.EdgeRuleWAFAction{
				Mode: api.EdgeWAFModeObserve, ParanoiaLevel: 2, AnomalyThreshold: api.EdgeWAFDefaultAnomalyThreshold,
				InspectBodyBytes: api.EdgeWAFDefaultInspectBodyBytes, ExcludeRuleIDs: []int{920350}}}})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	host := attackModeHost{store: mem, app: app, audits: &[]string{}, notif: &recordingNotifier{}}
	svc := &Service{Host: host}

	rule := newRule(state.EdgeRuleModeEnforce)
	if _, prob := svc.SwitchWAFToBlock(session, acct, app.ID, rule.ID); prob != nil {
		t.Fatalf("switch: %v", prob)
	}
	got, _ := mem.GetEdgeRuleByID(ctx, rule.ID)
	if w := got.Action.WAF; w.Mode != api.EdgeWAFModeBlock || w.ParanoiaLevel != 1 || !slices.Equal(w.ExcludeRuleIDs, []int{920350}) ||
		w.AnomalyThreshold != api.EdgeWAFDefaultAnomalyThreshold {
		t.Fatalf("after switch = %+v", w)
	}

	if _, prob := svc.SwitchWAFToBlock(session, acct, "another-app", newRule(state.EdgeRuleModeEnforce).ID); prob == nil || prob.Status != http.StatusNotFound {
		t.Fatalf("rule of another app: %v", prob)
	}
	logRule := newRule(state.EdgeRuleModeLog)
	if _, prob := svc.SwitchWAFToBlock(session, acct, app.ID, logRule.ID); prob == nil || prob.Status >= 500 {
		t.Fatalf("log-mode rule: %v", prob)
	}

	raced := newRule(state.EdgeRuleModeEnforce)
	store := &wafBlockRaceStore{MemStore: mem, edit: func() {
		if _, prob := svc.UpdateWAFExclusions(session, acct, raced.ID, api.EdgeWAFExclusionsRequest{Add: []int{942100}}); prob != nil {
			t.Errorf("concurrent exclusion: %v", prob)
		}
	}}
	racing := &Service{Host: wafBlockHost{attackModeHost: host, store: statetest.NewMem(store)}}
	if _, prob := racing.SwitchWAFToBlock(session, acct, app.ID, raced.ID); prob == nil || prob.Code != api.CodeEdgeRuleConflict {
		t.Fatalf("switch over a concurrent exclusion: %v, want a conflict", prob)
	}
	got, _ = mem.GetEdgeRuleByID(ctx, raced.ID)
	if w := got.Action.WAF; w.Mode != api.EdgeWAFModeObserve || !slices.Equal(w.ExcludeRuleIDs, []int{920350, 942100}) {
		t.Fatalf("after the refused switch = %+v, want observe with both exclusions", w)
	}
}
