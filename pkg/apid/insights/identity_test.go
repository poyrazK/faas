package insights_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f fixture) identify(t *testing.T, source string, ids ...api.AnalyticsIdentify) api.AnalyticsIdentitiesResult {
	t.Helper()
	res, _, err := insights.LinkIdentities(f.ctx, f.store, f.scope.EnvironmentID, source, ids, f.now)
	if err != nil || res == nil {
		t.Fatalf("LinkIdentities = %+v, %v", res, err)
	}
	return *res
}

// ADR-20261220100138 §2: once an anonymous identifier links to a user, a
// subject funnel counts the visitor's pre-sign-up events as the user's, for
// events recorded before the link too.
func TestIdentityJoinsAnonymousHistoryInFunnel(t *testing.T) {
	f := newFixture(t)
	a := f.customer(t, "a")
	h := time.Hour
	withSubject := func(e state.FlagConversionEvent, s string) state.FlagConversionEvent { e.Subject = s; return e }
	f.track(t,
		withSubject(f.ev(a, "landing", 5*h, nil), "anon-1"),
		withSubject(f.ev(a, "signup", 4*h, nil), "user-1"),
		withSubject(f.ev(a, "landing", 3*h, nil), "anon-2"),
	)
	funnel := func() api.InsightFunnel {
		t.Helper()
		got, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID, Range: f.week(),
			Request: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "landing"}, {Event: "signup"}}, Window: "24h", Unit: state.AnalyticsUnitSubject}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := funnel(); got.Steps[0].Units != 2 || got.Steps[1].Units != 0 {
		t.Fatalf("before identify steps = %+v; want 2 anonymous visitors, no sign-up", got.Steps)
	}
	if res := f.identify(t, state.AnalyticsSourceBrowser, api.AnalyticsIdentify{AnonymousID: "anon-1", Subject: "user-1"}); res.Linked != 1 {
		t.Fatalf("identify = %+v", res)
	}
	if got := funnel(); got.Steps[0].Units != 2 || got.Steps[1].Units != 1 {
		t.Fatalf("after identify steps = %+v; want user-1 (via anon-1) and anon-2 entering, user-1 signing up", got.Steps)
	}
}

// ADR-20261220100138 §1: the first link wins against browsers; app and
// server links may re-point; two users never merge; a user has a bounded
// number of anonymous identifiers; invalid identifiers are counted.
func TestIdentityLinkRules(t *testing.T) {
	f := newFixture(t)
	id := func(anon, user string) api.AnalyticsIdentify {
		return api.AnalyticsIdentify{AnonymousID: anon, Subject: user}
	}
	res := f.identify(t, state.AnalyticsSourceBrowser,
		id("anon-1", "user-1"),
		id("anon-1", "user-1"), // unchanged
		id("anon-1", "user-2"), // browser cannot re-point
		id("user-1", "user-3"), // user-1 has links: no user merge
		id("anon-9", "anon-1"), // anon-1 is anonymous: no chain
		id("same", "same"),     // no-op
		id("bad id", "user-1"), // invalid identifier
		id("anon-2", ""),       // invalid identifier
	)
	want := api.AnalyticsIdentitiesResult{Linked: 1, Unchanged: 2, Conflict: 3, Invalid: 2}
	if res != want {
		t.Fatalf("browser identities = %+v; want %+v", res, want)
	}
	if res := f.identify(t, state.AnalyticsSourceServer, id("anon-1", "user-2")); res.Linked != 1 {
		t.Fatalf("server re-point = %+v; want linked", res)
	}
	ids := make([]api.AnalyticsIdentify, 0, api.AnalyticsAnonymousIDsPerSubject+1)
	for i := range api.AnalyticsAnonymousIDsPerSubject {
		ids = append(ids, id("many-"+string(rune('a'+i/26))+string(rune('a'+i%26)), "user-9"))
	}
	ids = append(ids, id("one-too-many", "user-9"))
	if res := f.identify(t, state.AnalyticsSourceServer, ids...); res.Linked != api.AnalyticsAnonymousIDsPerSubject || res.Limit != 1 {
		t.Fatalf("bounded identities = %+v; want %d linked, 1 limit", res, api.AnalyticsAnonymousIDsPerSubject)
	}
}

// ADR-20261220100138 §2: experiments count subjects as exposed; a link
// never adds a linked anonymous identifier's events to a unit.
func TestExposureSubjectsIgnoreLinks(t *testing.T) {
	f := newFixture(t)
	a := f.customer(t, "a")
	h := time.Hour
	e := f.ev(a, "paid", 2*h, nil)
	e.Subject = "anon-1"
	f.track(t, e)
	f.identify(t, state.AnalyticsSourceServer, api.AnalyticsIdentify{AnonymousID: "anon-1", Subject: "user-1"})
	user := state.AnalyticsUnitRef{SubjectHash: state.AnalyticsSubjectHash(f.scope.EnvironmentID, "user-1")}
	steps := []state.AnalyticsStep{{Unit: user, After: f.now.Add(-10 * h), Deadline: f.now}}
	match := state.AnalyticsMatch{EnvironmentID: f.scope.EnvironmentID, Name: "paid"}
	resolved, err := f.store.AnalyticsNextSteps(f.ctx, match, state.AnalyticsUnitSubject, steps)
	if err != nil || len(resolved) != 1 {
		t.Fatalf("resolved next steps = %v, %v; want user-1 through anon-1", resolved, err)
	}
	exposed, err := f.store.AnalyticsNextSteps(f.ctx, match, state.AnalyticsUnitExposureSubject, steps)
	if err != nil || len(exposed) != 0 {
		t.Fatalf("exposure next steps = %v, %v; want none", exposed, err)
	}
}

// ADR-20261220100138 §3: an anonymous visitor's browser event needs no
// customer. It counts in subject insights, joins the user's history once
// linked, and is left out of customer insights and of experiments.
func TestAnonymousVisitorWithoutCustomer(t *testing.T) {
	f := newFixture(t)
	a := f.customer(t, "a")
	h := time.Hour
	visit := func(ago time.Duration, subject string) state.FlagConversionEvent {
		e := f.ev("", "landing", ago, nil)
		e.Subject = subject
		return e
	}
	in := state.FlagEventIngest{Scope: f.scope, Quota: 1000, MaxNames: 10, Now: f.now, Analytics: true, MaxPropertyKeys: 10,
		Source: state.AnalyticsSourceBrowser, Events: []state.FlagConversionEvent{visit(5*h, "anon-1"), visit(4*h, "anon-2"), visit(3*h, "")}}
	if res, err := f.store.IngestFlagEvents(f.ctx, in); err != nil || res.Accepted != 0 || res.DroppedUnknownCustomer != 3 {
		t.Fatalf("ingest while off = %+v, %v; want all dropped", res, err)
	}
	in.Anonymous, in.AnonymousQuota = true, 500
	if res, err := f.store.IngestFlagEvents(f.ctx, in); err != nil || res.Accepted != 0 || res.DroppedNameLimit != 2 {
		t.Fatalf("ingest under a new name = %+v, %v; want none, a visitor registers no name", res, err)
	}
	f.track(t, f.ev(a, "landing", 30*24*h, nil)) // registers the name, outside the queried week
	if res, err := f.store.IngestFlagEvents(f.ctx, in); err != nil || res.Accepted != 2 || res.DroppedUnknownCustomer != 1 {
		t.Fatalf("browser ingest = %+v, %v; want the two with a subject", res, err)
	}
	server := in
	server.Source = state.AnalyticsSourceServer
	if res, err := f.store.IngestFlagEvents(f.ctx, server); err != nil || res.Accepted != 0 {
		t.Fatalf("server ingest = %+v, %v; want none", res, err)
	}
	signup := f.ev(a, "signup", 2*h, nil)
	signup.Subject = "user-1"
	f.track(t, signup)
	f.identify(t, state.AnalyticsSourceBrowser, api.AnalyticsIdentify{AnonymousID: "anon-1", Subject: "user-1"})

	for unit, want := range map[string][2]int64{state.AnalyticsUnitSubject: {2, 1}, state.AnalyticsUnitCustomer: {0, 0}} {
		got, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID, Range: f.week(),
			Request: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "landing"}, {Event: "signup"}}, Window: "24h", Unit: unit}})
		if err != nil || got.Steps[0].Units != want[0] || got.Steps[1].Units != want[1] {
			t.Errorf("%s funnel = %+v, %v; want %v", unit, got.Steps, err, want)
		}
		series, err := insights.Series(f.ctx, f.store, insights.SeriesQuery{EnvironmentID: f.scope.EnvironmentID, Event: "landing", Unit: unit, Range: f.week(), Now: f.now})
		var events int64
		for _, p := range series.Points {
			events += p.Events
		}
		if err != nil || events != want[0] {
			t.Errorf("%s series = %d events, %v; want %d", unit, events, err, want[0])
		}
	}
	steps := []state.AnalyticsStep{{Unit: state.AnalyticsUnitRef{SubjectHash: state.AnalyticsSubjectHash(f.scope.EnvironmentID, "anon-1")}, After: f.now.Add(-10 * h), Deadline: f.now}}
	next, err := f.store.AnalyticsNextSteps(f.ctx, state.AnalyticsMatch{EnvironmentID: f.scope.EnvironmentID, Name: "landing"}, state.AnalyticsUnitExposureSubject, steps)
	if err != nil || len(next) != 0 {
		t.Fatalf("experiment next steps = %v, %v; a browser event must not convert", next, err)
	}
}
