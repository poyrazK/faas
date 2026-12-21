package insights_test

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f fixture) profiles(t *testing.T, source string, max int64, ids []api.AnalyticsIdentify, sets ...api.AnalyticsProfileSet) api.AnalyticsProfilesResult {
	t.Helper()
	res, err := insights.ApplyProfiles(f.ctx, f.store, f.scope.EnvironmentID, source, max, ids, sets, f.now)
	if err != nil || res == nil {
		t.Fatalf("ApplyProfiles = %+v, %v", res, err)
	}
	return *res
}

func (f fixture) profile(t *testing.T, subject string) map[string]string {
	t.Helper()
	p, err := f.store.GetAnalyticsProfile(f.ctx, f.scope.EnvironmentID, state.AnalyticsSubjectHash(f.scope.EnvironmentID, subject))
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return p.Properties
}

// ADR-20261220100138 §4: identify properties and profile sets merge into
// the user's profile; unset removes; an anonymous identifier's set reaches
// the user it links to; a browser key creates no profile, from an identify
// or a set.
func TestProfilesMergeAndResolve(t *testing.T) {
	f := newFixture(t)
	ids := []api.AnalyticsIdentify{{AnonymousID: "anon-1", Subject: "user-1", Properties: map[string]string{"plan": "free", "company": "acme"}}}
	f.identify(t, state.AnalyticsSourceBrowser, ids...)
	if res := f.profiles(t, state.AnalyticsSourceBrowser, 10, ids); res.UnknownSubject != 1 || f.profile(t, "user-1") != nil {
		t.Fatalf("browser identify properties = %+v; want unknown subject, no profile", res)
	}
	if res := f.profiles(t, state.AnalyticsSourceServer, 10, ids); res.Updated != 1 {
		t.Fatalf("server identify properties = %+v", res)
	}
	res := f.profiles(t, state.AnalyticsSourceBrowser, 10, nil,
		api.AnalyticsProfileSet{Subject: "anon-1", Properties: map[string]string{"plan": "pro"}, Unset: []string{"company"}},
		api.AnalyticsProfileSet{Subject: "anon-9", Properties: map[string]string{"plan": "pro"}},
		api.AnalyticsProfileSet{Subject: "user-1"},
		api.AnalyticsProfileSet{Subject: "user-1", Properties: map[string]string{"Bad Key": "x"}},
		api.AnalyticsProfileSet{Subject: "user-1", Properties: map[string]string{"role": strings.Repeat("x", api.AnalyticsPropertyValueMaxBytes+1)}},
	)
	if res.Updated != 1 || res.UnknownSubject != 1 || res.Invalid != 3 {
		t.Fatalf("sets = %+v; want 1 updated, 1 unknown subject, 3 invalid", res)
	}
	if got := f.profile(t, "user-1"); !maps.Equal(got, map[string]string{"plan": "pro"}) {
		t.Fatalf("user-1 profile = %v; want plan=pro only", got)
	}
	if got := f.profile(t, "anon-1"); !maps.Equal(got, map[string]string{"plan": "pro"}) {
		t.Fatalf("anon-1 resolves to %v; want user-1's profile", got)
	}
	if got := f.profile(t, "anon-9"); got != nil {
		t.Fatalf("anon-9 profile = %v; a browser set must not create one", got)
	}
	// A server names users, so its set creates the profile.
	if res := f.profiles(t, state.AnalyticsSourceServer, 10, nil, api.AnalyticsProfileSet{Subject: "user-2", Properties: map[string]string{"plan": "scale"}}); res.Updated != 1 {
		t.Fatalf("server set = %+v", res)
	}
	if res, err := insights.ApplyProfiles(f.ctx, f.store, f.scope.EnvironmentID, state.AnalyticsSourceApp, 10, nil, nil, f.now); res != nil || err != nil {
		t.Fatalf("empty batch = %+v, %v; want no result", res, err)
	}
}

// ADR-20261220100138 §4: the plan bounds profiles per environment, a
// profile holds at most AnalyticsProfilePropertiesMax properties and an
// environment at most AnalyticsProfileKeysPerEnvironment keys; what is over
// is dropped and counted while existing profiles keep updating.
func TestProfileLimits(t *testing.T) {
	f := newFixture(t)
	set := func(subject string, props map[string]string) api.AnalyticsProfileSet {
		return api.AnalyticsProfileSet{Subject: subject, Properties: props}
	}
	res := f.profiles(t, state.AnalyticsSourceServer, 2, nil,
		set("u1", map[string]string{"plan": "a"}), set("u2", map[string]string{"plan": "b"}), set("u3", map[string]string{"plan": "c"}),
		set("u1", map[string]string{"plan": "z"}))
	if res.Updated != 3 || res.Limit != 1 {
		t.Fatalf("profile cap = %+v; want u1, u2 and u1 again written, u3 over the cap", res)
	}
	if got := f.profile(t, "u1"); got["plan"] != "z" || f.profile(t, "u3") != nil {
		t.Fatalf("u1 = %v, u3 = %v", got, f.profile(t, "u3"))
	}
	if res := f.profiles(t, state.AnalyticsSourceServer, 0, nil, set("u9", map[string]string{"plan": "a"})); res.Limit != 1 {
		t.Fatalf("zero cap = %+v", res)
	}
	// Ten properties fit; an eleventh key is dropped, an existing one
	// still updates.
	ten := map[string]string{}
	for _, k := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		ten[k] = "1"
	}
	f.profiles(t, state.AnalyticsSourceServer, 2, nil, set("u1", ten))
	res = f.profiles(t, state.AnalyticsSourceServer, 2, nil, set("u1", map[string]string{"k": "1", "a": "2"}))
	if res.Updated != 1 || res.DroppedKeys != 1 {
		t.Fatalf("eleventh key = %+v; want it dropped", res)
	}
	if got := f.profile(t, "u1"); len(got) != api.AnalyticsProfilePropertiesMax || got["a"] != "2" || got["k"] != "" {
		t.Fatalf("u1 = %v", got)
	}
}

// ADR-20261220100138 §4: a subject query filters by "profile.<key>" and
// breaks down by "profile:KEY" using the user's current profile, through
// identity links; account queries refuse both.
func TestProfileFiltersAndBreakdowns(t *testing.T) {
	f := newFixture(t)
	a := f.customer(t, "a")
	h := time.Hour
	ev := func(name string, ago time.Duration, subject string) state.FlagConversionEvent {
		e := f.ev(a, name, ago, nil)
		e.Subject = subject
		return e
	}
	f.track(t,
		ev("landing", 6*h, "anon-1"), ev("signup", 5*h, "user-1"),
		ev("landing", 6*h, "user-2"), ev("signup", 4*h, "user-2"),
		ev("landing", 6*h, "user-3"),
	)
	f.identify(t, state.AnalyticsSourceServer, api.AnalyticsIdentify{AnonymousID: "anon-1", Subject: "user-1"})
	f.profiles(t, state.AnalyticsSourceServer, 10, nil,
		api.AnalyticsProfileSet{Subject: "user-1", Properties: map[string]string{"plan": "pro"}},
		api.AnalyticsProfileSet{Subject: "user-2", Properties: map[string]string{"plan": "free"}})
	env, subject := f.scope.EnvironmentID, state.AnalyticsUnitSubject

	series, err := insights.Series(f.ctx, f.store, insights.SeriesQuery{EnvironmentID: env, Range: f.week(), Event: "landing", Unit: subject,
		By: "profile:plan"})
	if err != nil {
		t.Fatal(err)
	}
	units := map[string]int64{}
	for _, p := range series.Points {
		units[p.Breakdown] += p.Units
	}
	if !maps.Equal(units, map[string]int64{"pro": 1, "free": 1, api.InsightsNone: 1}) {
		t.Fatalf("landing by profile:plan = %v; want anon-1 counted as pro through its link", units)
	}
	series, err = insights.Series(f.ctx, f.store, insights.SeriesQuery{EnvironmentID: env, Range: f.week(), Event: "landing", Unit: subject,
		Where: map[string]string{"profile.plan": "pro"}})
	if err != nil || len(series.Points) != 1 || series.Points[0].Units != 1 {
		t.Fatalf("landing where profile.plan=pro = %+v, %v; want one user", series.Points, err)
	}

	funnel, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: env, Range: f.week(),
		Request: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "landing"}, {Event: "signup"}}, Window: "24h", Unit: subject, By: "profile:plan"}})
	if err != nil {
		t.Fatal(err)
	}
	converted := map[string]int64{}
	for _, b := range funnel.Breakdowns {
		converted[b.Value] = b.Steps[1].Units
	}
	if !maps.Equal(converted, map[string]int64{"pro": 1, "free": 1, api.InsightsNone: 0}) {
		t.Fatalf("funnel by profile:plan sign-ups = %v", converted)
	}
	funnel, err = insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: env, Range: f.week(),
		Request: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "landing", Where: map[string]string{"profile.plan": "free"}}, {Event: "signup"}},
			Window: "24h", Unit: subject}})
	if err != nil || funnel.Steps[0].Units != 1 || funnel.Steps[1].Units != 1 {
		t.Fatalf("funnel of free users = %+v, %v; want user-2 only", funnel.Steps, err)
	}

	for name, q := range map[string]insights.SeriesQuery{
		"filter":    {EnvironmentID: env, Range: f.week(), Event: "landing", Where: map[string]string{"profile.plan": "pro"}},
		"breakdown": {EnvironmentID: env, Range: f.week(), Event: "landing", By: "profile:plan"},
		"bad key":   {EnvironmentID: env, Range: f.week(), Event: "landing", Unit: subject, Where: map[string]string{"profile.Bad": "x"}},
	} {
		if _, err := insights.Series(f.ctx, f.store, q); !errors.Is(err, insights.ErrInvalid) {
			t.Errorf("%s on an account query: err = %v; want invalid", name, err)
		}
	}
}

// ADR-20261220100138 §1, §4: an identify whose link is refused writes no
// profile, a user with a profile cannot become another user's anonymous
// identifier, and a value holding NUL is invalid.
func TestProfilesFollowAcceptedLinks(t *testing.T) {
	f := newFixture(t)
	f.identify(t, state.AnalyticsSourceBrowser, api.AnalyticsIdentify{AnonymousID: "anon-1", Subject: "user-1"})
	f.profiles(t, state.AnalyticsSourceServer, 10, nil, api.AnalyticsProfileSet{Subject: "user-1", Properties: map[string]string{"plan": "free"}})

	steal := api.AnalyticsIdentify{AnonymousID: "anon-1", Subject: "user-2", Properties: map[string]string{"plan": "pro"}}
	res, accepted, err := insights.LinkIdentities(f.ctx, f.store, f.scope.EnvironmentID, state.AnalyticsSourceServer, []api.AnalyticsIdentify{steal}, f.now)
	if err != nil || res.Linked != 1 || len(accepted) != 1 {
		t.Fatalf("server re-point = %+v %v, %v; want linked and accepted", res, accepted, err)
	}
	res, accepted, err = insights.LinkIdentities(f.ctx, f.store, f.scope.EnvironmentID, state.AnalyticsSourceBrowser,
		[]api.AnalyticsIdentify{{AnonymousID: "anon-1", Subject: "user-3", Properties: map[string]string{"plan": "scale"}}}, f.now)
	if err != nil || res.Conflict != 1 || len(accepted) != 0 {
		t.Fatalf("browser re-point = %+v %v, %v; want conflict, none accepted", res, accepted, err)
	}
	if got := f.profile(t, "user-3"); got != nil {
		t.Fatalf("user-3 profile = %v; a refused link writes none", got)
	}
	// user-1 has a profile, so it is a user and not an anonymous identifier.
	if got := f.identify(t, state.AnalyticsSourceBrowser, api.AnalyticsIdentify{AnonymousID: "user-1", Subject: "user-4"}); got.Conflict != 1 {
		t.Fatalf("link profiled user-1 as anonymous = %+v; want conflict", got)
	}
	if res := f.profiles(t, state.AnalyticsSourceServer, 10, nil, api.AnalyticsProfileSet{Subject: "user-1", Properties: map[string]string{"plan": "a\x00"}}); res.Invalid != 1 {
		t.Fatalf("NUL value = %+v; want invalid", res)
	}
}
