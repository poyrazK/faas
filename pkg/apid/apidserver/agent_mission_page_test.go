package apidserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/middleware"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// fakeMissionReviews is an agent store with one mission of account owner.
type fakeMissionReviews struct {
	agents.Store
	owner     string
	mission   agentstore.MissionView
	raisedTo  int64
	cancelled bool
}

func (f *fakeMissionReviews) MissionOwner(_ context.Context, id string) (string, string, error) {
	if id != f.mission.ID {
		return "", "", agentstore.ErrNotFound
	}
	return f.owner, "", nil
}

func (f *fakeMissionReviews) AccountMission(_ context.Context, accountID, id string, _ time.Time) (agentstore.MissionView, error) {
	if accountID != f.owner || id != f.mission.ID {
		return agentstore.MissionView{}, agentstore.ErrNotFound
	}
	return f.mission, nil
}

func (f *fakeMissionReviews) RaiseAccountMissionBudget(_ context.Context, accountID, id string, cents int64, _ time.Time) (agentstore.MissionView, error) {
	if accountID != f.owner || id != f.mission.ID {
		return agentstore.MissionView{}, agentstore.ErrNotFound
	}
	if cents <= f.mission.BudgetCents {
		return agentstore.MissionView{}, agentstore.ErrMissionBudget
	}
	f.raisedTo, f.mission.BudgetCents = cents, cents
	return f.mission, nil
}

func (f *fakeMissionReviews) CancelAccountMission(_ context.Context, accountID, id string, _ time.Time) (agentstore.MissionView, error) {
	if accountID != f.owner || id != f.mission.ID {
		return agentstore.MissionView{}, agentstore.ErrNotFound
	}
	f.cancelled, f.mission.State = true, agentstore.MissionCancelled
	return f.mission, nil
}

// The mission budget review page (ADR-20261218143724 slice 1d): the owning
// account sees spend and budget and raises (after a recent sign-in) or
// cancels; anyone else sees nothing.
func TestAgentMissionReviewPage(t *testing.T) {
	srv, store := newCliAuthTestServer(t)
	ctx := t.Context()
	owner, err := store.CreateAccount(ctx, "mission-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAccount(ctx, "stranger@example.com", api.PlanPro); err != nil {
		t.Fatal(err)
	}
	fake := &fakeMissionReviews{owner: owner.ID, mission: agentstore.MissionView{Mission: agentstore.Mission{
		ID: "0193b6e4-0000-7000-8000-000000000001", Title: "Quarterly research", State: agentstore.MissionOpen,
		RootApp: "lead", BudgetCents: 100, SpentMillicents: 101_000, DeadlineAt: time.Now().Add(time.Hour),
	}, WaitingCalls: 2}}
	srv.apid.agentAPI = &agents.Handler{Store: fake}
	id := fake.mission.ID

	open := func(email string) (*httptest.ResponseRecorder, string, string) {
		session := srv.issueBrowserSessionForTest(t, email)
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/cli-auth?agent_mission="+url.QueryEscape(id), nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		srv.ServeHTTP(rec, r)
		form := ""
		if m := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(rec.Body.String()); len(m) == 2 {
			form = m[1]
		}
		var cookie string
		for _, c := range rec.Result().Cookies() {
			if c.Name == middleware.CookieNameAuthenticated {
				cookie = c.Value
			}
		}
		return rec, session, cookie + "|" + form
	}
	post := func(session, csrf string, values url.Values) *httptest.ResponseRecorder {
		cookie, form, _ := strings.Cut(csrf, "|")
		values.Set("agent_mission", id)
		values.Set(middleware.FormFieldName, form)
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/cli-auth", strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		r.AddCookie(&http.Cookie{Name: middleware.CookieNameAuthenticated, Value: cookie})
		srv.ServeHTTP(rec, r)
		return rec
	}

	if rec, _, _ := open("stranger@example.com"); !strings.Contains(rec.Body.String(), "unavailable for the signed-in account") {
		t.Fatalf("stranger page = %d %s", rec.Code, rec.Body)
	}
	page, session, csrf := open("mission-owner@example.com")
	body := page.Body.String()
	for _, want := range []string{"Quarterly research", "$1.01", "$1.00 budget", `value="2.00"`, "Raise the budget", "Cancel the mission", "started by <code>lead</code>"} {
		if page.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("owner page = %d, missing %q:\n%s", page.Code, want, body)
		}
	}
	fake.mission.RootApp, fake.mission.StartedBy = "", "ada@example.com"
	if rec, _, _ := open("mission-owner@example.com"); !strings.Contains(rec.Body.String(), "started by <code>ada@example.com</code>") {
		t.Fatalf("a mission without a root app does not say who started it:\n%s", rec.Body)
	}
	if rec := post(session, csrf, url.Values{"decision": {"raise"}, "budget": {"abc"}}); rec.Code != http.StatusBadRequest || fake.raisedTo != 0 {
		t.Fatalf("bad amount = %d, raised %d", rec.Code, fake.raisedTo)
	}
	if rec := post(session, csrf, url.Values{"decision": {"raise"}, "budget": {"0.50"}}); rec.Code != http.StatusConflict || fake.raisedTo != 0 {
		t.Fatalf("lower amount = %d, raised %d", rec.Code, fake.raisedTo)
	}
	AgeSignInsForTest(t, 2*api.RecentSignInWindow)
	if rec := post(session, csrf, url.Values{"decision": {"raise"}, "budget": {"5"}}); rec.Code != http.StatusSeeOther || fake.raisedTo != 0 {
		t.Fatalf("stale raise = %d, raised %d; want a redirect to sign in again", rec.Code, fake.raisedTo)
	}
	recentSignInNow = time.Now
	if rec := post(session, csrf, url.Values{"decision": {"raise"}, "budget": {"$5.5"}}); rec.Code != http.StatusOK || fake.raisedTo != 550 ||
		!strings.Contains(rec.Body.String(), "raised the mission's budget to $5.50") {
		t.Fatalf("raise = %d raised %d %s", rec.Code, fake.raisedTo, rec.Body)
	}
	if rec := post(session, csrf, url.Values{"decision": {"cancel"}}); rec.Code != http.StatusOK || !fake.cancelled {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body)
	}
	if rec, _, _ := open("mission-owner@example.com"); !strings.Contains(rec.Body.String(), "already finished") {
		t.Fatalf("cancelled mission page = %s", rec.Body)
	}
}

func TestParseBudgetUSD(t *testing.T) {
	for in, want := range map[string]int64{"25": 2500, "$12.5": 1250, " 0.01 ": 1, "1000": 100_000} {
		if got, err := parseBudgetUSD(in); err != nil || got != want {
			t.Errorf("parseBudgetUSD(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "1.", ".5", "1.234", "-1", "1e3", "1000.01", "99999999999"} {
		if _, err := parseBudgetUSD(in); err == nil {
			t.Errorf("parseBudgetUSD(%q) accepted", in)
		}
	}
}
