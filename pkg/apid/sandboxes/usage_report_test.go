// adr: 20261223210000 §3 — GET /v1/sandbox-usage totals an account's billed
// sandbox running time and groups it by one label's value.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type usageReportCall struct {
	account, key string
	from, to     time.Time
	limit        int
}

func (f *fakeStore) SandboxRunningUseByLabel(_ context.Context, accountID, key string, from, to time.Time, limit int) (agentstore.SandboxLabelUses, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usageReport = usageReportCall{accountID, key, from, to, limit}
	return f.labelUses, f.err
}

func TestUsageReportGroupsByLabel(t *testing.T) {
	f := newFixture(t)
	const gbHour = 1024 * 3600
	f.store.labelUses = agentstore.SandboxLabelUses{MBSeconds: 7 * gbHour, Sessions: 6, GroupCount: 5, Groups: []agentstore.SandboxLabelUse{
		{Value: "search", Labelled: true, MBSeconds: 3 * gbHour, Sessions: 2}, {MBSeconds: 2 * gbHour, Sessions: 1}}}
	var got api.SandboxUsageReport
	if code := f.call(t, f.h.UsageReport, pro(), http.MethodGet, "/v1/sandbox-usage?group_by=team&from=2026-12-01T01:00:00%2B01:00&to=2026-12-08T00:00:00Z", "", "", &got); code != http.StatusOK {
		t.Fatalf("report = %d", code)
	}
	from, to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	if f.store.usageReport != (usageReportCall{account, "team", from, to, api.SandboxUsageGroupsMax}) {
		t.Fatalf("store read %+v", f.store.usageReport)
	}
	if !got.From.Equal(from) || !got.To.Equal(to) || got.GroupBy != "team" || math.Abs(got.GBHours-7) > 1e-9 || got.Sessions != 6 ||
		got.ValueMillicents != 7*api.OverageMillicentsPerGBHour || got.RateMillicentsPerGBHour != api.OverageMillicentsPerGBHour || got.GroupsOmitted != 3 {
		t.Fatalf("report %+v", got)
	}
	if len(got.Groups) != 2 || got.Groups[0].Value != "search" || got.Groups[0].Unlabelled || got.Groups[0].ValueMillicents != 3*api.OverageMillicentsPerGBHour ||
		!got.Groups[1].Unlabelled || got.Groups[1].Value != "" || got.Groups[1].Sessions != 1 {
		t.Fatalf("groups %+v", got.Groups)
	}
	// Without a label there are totals and no groups, and the window is the
	// UTC month so far.
	f.store.labelUses = agentstore.SandboxLabelUses{MBSeconds: gbHour, Sessions: 1, GroupCount: 1, Groups: []agentstore.SandboxLabelUse{{MBSeconds: gbHour, Sessions: 1}}}
	var raw map[string]json.RawMessage
	if code := f.call(t, f.h.UsageReport, pro(), http.MethodGet, "/v1/sandbox-usage", "", "", &raw); code != http.StatusOK || string(raw["groups"]) != "[]" ||
		string(raw["sessions"]) != "1" || raw["group_by"] != nil || raw["groups_omitted"] != nil {
		t.Fatalf("totals = %d %s", code, raw)
	}
	now := f.now.UTC()
	if c := f.store.usageReport; !c.from.Equal(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)) || !c.to.Equal(now) {
		t.Fatalf("default window %+v", c)
	}
}

func TestUsageReportRefusesBadInput(t *testing.T) {
	f := newFixture(t)
	for query, want := range map[string]int{
		"group_by=not%20a%20key": http.StatusBadRequest,
		"from=yesterday":         http.StatusUnprocessableEntity,
		"from=2026-10-01T00:00:00Z&to=2026-12-01T00:00:00Z": http.StatusUnprocessableEntity,
		"from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z": http.StatusUnprocessableEntity,
	} {
		var p api.Problem
		if code := f.call(t, f.h.UsageReport, pro(), http.MethodGet, "/v1/sandbox-usage?"+query, "", "", &p); code != want || p.Code == "" {
			t.Errorf("%s = %d %+v, want %d", query, code, p, want)
		}
	}
}

// adr: 20261223210000 §2 — a session says whether it ended in an error only
// once it has ended.
func TestSessionSaysWhetherItEndedInError(t *testing.T) {
	f := newFixture(t)
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	for _, tc := range []struct{ state, code, want string }{
		{agentstore.SandboxReady, "", ""}, {agentstore.SandboxPaused, "docker_unavailable", ""},
		{agentstore.SandboxClosed, "budget_exhausted", "false"}, {agentstore.SandboxExpired, "idle", "false"}, {agentstore.SandboxFailed, "vm_lost", "true"},
	} {
		f.store.sessions[0].State, f.store.sessions[0].OutcomeCode = tc.state, tc.code
		var raw map[string]json.RawMessage
		if code := f.call(t, f.h.Get, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID, "", sb.ID, &raw); code != http.StatusOK || string(raw["ended_in_error"]) != tc.want {
			t.Errorf("%s: %d ended_in_error=%s, want %q", tc.state, code, raw["ended_in_error"], tc.want)
		}
	}
}
