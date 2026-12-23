//go:build !no_pg

package state_test

import (
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261220100138 §1–§2 on Postgres: link rules, resolution in every
// subject primitive and the event series, no resolution for exposure
// subjects, and link expiry with the plan's retention.
func TestPg_AnalyticsSubjectLinks(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "identity-pg")
	s, ctx := f.s, f.ctx
	a := f.tenant("a")
	now := time.Now().UTC().Truncate(time.Second)
	h := time.Hour
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	hash := func(v string) []byte { return state.AnalyticsSubjectHash(f.env, v) }
	ev := func(name string, ago time.Duration, subject string, flags map[string]string) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: a, Name: name, At: now.Add(-ago), Subject: subject, Flags: flags}
	}
	if _, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 10,
		Events: []state.FlagConversionEvent{
			ev("landing", 6*h, "anon-1", map[string]string{"hero": "b"}),
			ev("signup", 5*h, "user-1", nil),
			ev("landing", 4*h, "anon-2", nil),
			ev("return", 1*h, "anon-1", nil),
		}}); err != nil {
		t.Fatal(err)
	}
	link := func(source string, max int, pairs ...[2]string) state.AnalyticsLinkResult {
		t.Helper()
		links := make([]state.AnalyticsSubjectLink, 0, len(pairs))
		for _, p := range pairs {
			links = append(links, state.AnalyticsSubjectLink{AnonymousHash: hash(p[0]), SubjectHash: hash(p[1]), Source: source, At: now})
		}
		res, err := s.LinkAnalyticsSubjects(ctx, f.env, links, max)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if got := link(state.AnalyticsSourceBrowser, 100, [2]string{"anon-1", "user-1"}, [2]string{"anon-1", "user-2"},
		[2]string{"user-1", "user-3"}, [2]string{"x", "anon-1"}); !reflect.DeepEqual(got, state.AnalyticsLinkResult{Linked: 1, Conflict: 3, Accepted: []bool{true, false, false, false}}) {
		t.Fatalf("browser links = %+v", got)
	}
	if got := link(state.AnalyticsSourceServer, 1, [2]string{"anon-2", "user-1"}); got.Limit != 1 {
		t.Fatalf("bounded link = %+v; want limit", got)
	}

	match := state.AnalyticsMatch{EnvironmentID: f.env, Name: "landing", From: now.Add(-24 * h), Until: now}
	entries, err := s.AnalyticsEntries(ctx, match, state.AnalyticsUnitSubject, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v; want user-1 (via anon-1) and anon-2", entries, err)
	}
	var user state.AnalyticsUnitRef
	for _, e := range entries {
		if string(e.Unit.SubjectHash) == string(hash("user-1")) {
			user = e.Unit
		}
	}
	if user.SubjectHash == nil {
		t.Fatalf("entries = %+v; want anon-1's landing under user-1", entries)
	}
	steps := []state.AnalyticsStep{{Unit: user, After: now.Add(-7 * h), Deadline: now}}
	signup := state.AnalyticsMatch{EnvironmentID: f.env, Name: "signup"}
	if next, err := s.AnalyticsNextSteps(ctx, signup, state.AnalyticsUnitSubject, steps); err != nil || len(next) != 1 {
		t.Fatalf("resolved next steps = %v, %v", next, err)
	}
	ret := state.AnalyticsMatch{EnvironmentID: f.env, Name: "return"}
	if next, err := s.AnalyticsNextSteps(ctx, ret, state.AnalyticsUnitSubject, steps); err != nil || len(next) != 1 {
		t.Fatalf("resolved next steps through anon-1 = %v, %v", next, err)
	}
	if next, err := s.AnalyticsNextSteps(ctx, ret, state.AnalyticsUnitExposureSubject, steps); err != nil || len(next) != 0 {
		t.Fatalf("exposure next steps = %v, %v; want none", next, err)
	}
	flags, err := s.AnalyticsUnitFlags(ctx, f.env, state.AnalyticsUnitSubject, "hero", []state.AnalyticsUnitRef{user}, now.Add(-24*h), now)
	if err != nil || flags[user.Key()] != "b" {
		t.Fatalf("unit flags = %v, %v; want anon-1's decision", flags, err)
	}
	returns, err := s.AnalyticsReturns(ctx, ret, state.AnalyticsUnitSubject,
		[]state.AnalyticsCohortUnit{{Unit: user, FirstAt: now.Add(-6 * h), Cohort: now.Add(-6 * h)}}, h, 12)
	if err != nil || len(returns) != 1 || returns[0].Units != 1 {
		t.Fatalf("returns = %+v, %v", returns, err)
	}
	rows, err := s.AnalyticsEventSeries(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: state.AnalyticsMatch{EnvironmentID: f.env, Name: "landing",
		From: now.Add(-24 * h), Until: now}, Bucket: 24 * h, Unit: state.AnalyticsUnitSubject})
	var units int64
	for _, r := range rows {
		units += r.Units
	}
	if err != nil || units != 2 {
		t.Fatalf("series = %+v, %v; want 2 units", rows, err)
	}

	if _, err := f.pool.Exec(ctx, `UPDATE analytics_subject_links SET linked_at = now() - interval '400 days' WHERE environment_id = $1`, f.env); err != nil {
		t.Fatal(err)
	}
	acct, err := s.AccountByID(ctx, f.acct)
	if err != nil {
		t.Fatal(err)
	}
	links := func() int {
		t.Helper()
		var n int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM analytics_subject_links WHERE environment_id = $1`, f.env).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sweep := func() {
		t.Helper()
		if _, err := s.SweepAnalyticsEvents(ctx, now, map[string]int{string(acct.Plan): 30}, 100, 10); err != nil {
			t.Fatal(err)
		}
	}
	// A link made long ago lives while its anonymous identifier has events
	// inside retention, and expires with them.
	before := links()
	if sweep(); before == 0 || links() != before {
		t.Fatalf("links after sweep = %d; want all %d kept while their events are inside retention", links(), before)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE analytics_events SET at = now() - interval '400 days' WHERE environment_id = $1`, f.env); err != nil {
		t.Fatal(err)
	}
	if sweep(); links() != 0 {
		t.Fatalf("links after their events expired = %d; want 0", links())
	}
}

// ADR-20261220100138 §4 on Postgres: profile merge, link resolution, the
// profile, property and key bounds, and expiry with the plan's retention.
func TestPg_AnalyticsSubjectProfiles(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "profiles-pg")
	s, ctx := f.s, f.ctx
	now := time.Now().UTC().Truncate(time.Second)
	hash := func(v string) []byte { return state.AnalyticsSubjectHash(f.env, v) }
	limits := state.AnalyticsProfileLimits{MaxProfiles: 2, MaxProperties: 2, MaxKeys: 3}
	apply := func(at time.Time, ups ...state.AnalyticsProfileUpdate) state.AnalyticsProfileResult {
		t.Helper()
		for i := range ups {
			ups[i].At = at
		}
		res, err := s.ApplyAnalyticsProfiles(ctx, f.env, ups, limits)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	up := func(subject string, create bool, set map[string]string, unset ...string) state.AnalyticsProfileUpdate {
		return state.AnalyticsProfileUpdate{SubjectHash: hash(subject), Set: set, Unset: unset, Create: create}
	}
	profile := func(subject string) map[string]string {
		t.Helper()
		p, err := s.GetAnalyticsProfile(ctx, f.env, hash(subject))
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return p.Properties
	}
	if _, err := s.LinkAnalyticsSubjects(ctx, f.env, []state.AnalyticsSubjectLink{
		{AnonymousHash: hash("anon-1"), SubjectHash: hash("user-1"), Source: state.AnalyticsSourceBrowser, At: now}}, 10); err != nil {
		t.Fatal(err)
	}
	old := now.AddDate(0, 0, -40)
	res := apply(old,
		up("user-1", true, map[string]string{"plan": "free", "company": "acme"}),
		up("anon-1", false, map[string]string{"plan": "pro", "role": "admin"}, "company"),
		up("anon-9", false, map[string]string{"plan": "pro"}),
		up("user-2", true, map[string]string{"plan": "scale", "seats": "4"}),
		up("user-3", true, map[string]string{"plan": "free"}))
	want := state.AnalyticsProfileResult{Updated: 3, Unknown: 1, Limit: 1, DroppedKeys: 1}
	if res != want {
		t.Fatalf("apply = %+v; want %+v (seats is a fourth key of the environment)", res, want)
	}
	if got := profile("anon-1"); !maps.Equal(got, map[string]string{"plan": "pro", "role": "admin"}) {
		t.Fatalf("user-1 via anon-1 = %v", got)
	}
	if got := profile("user-2"); !maps.Equal(got, map[string]string{"plan": "scale"}) {
		t.Fatalf("user-2 = %v", got)
	}
	// A full profile drops a new key and still updates an existing one.
	if res := apply(old, up("user-1", true, map[string]string{"company": "acme", "plan": "scale"})); res.Updated != 1 || res.DroppedKeys != 1 {
		t.Fatalf("full profile = %+v", res)
	}
	if got := profile("user-1"); !maps.Equal(got, map[string]string{"plan": "scale", "role": "admin"}) {
		t.Fatalf("user-1 = %v", got)
	}
	// A user with a profile is never someone else's anonymous identifier.
	if res, err := s.LinkAnalyticsSubjects(ctx, f.env, []state.AnalyticsSubjectLink{
		{AnonymousHash: hash("user-2"), SubjectHash: hash("user-5"), Source: state.AnalyticsSourceBrowser, At: now}}, 10); err != nil ||
		res.Conflict != 1 || len(res.Accepted) != 1 || res.Accepted[0] {
		t.Fatalf("link a profiled user as anonymous = %+v, %v; want conflict", res, err)
	}
	// Both were last set outside retention. user-1 is active through its
	// anonymous identifier and keeps its profile; user-2 has no event and
	// expires.
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	if _, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 10,
		Events: []state.FlagConversionEvent{{CustomerID: f.tenant("a"), Name: "visit", At: now.Add(-time.Hour), Subject: "anon-1"}}}); err != nil {
		t.Fatal(err)
	}
	acct, err := s.AccountByID(ctx, f.acct)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepAnalyticsEvents(ctx, now, map[string]int{string(acct.Plan): 30}, 100, 10); err != nil {
		t.Fatal(err)
	}
	if profile("user-1") == nil || profile("user-2") != nil {
		t.Fatalf("after sweep user-1 = %v, user-2 = %v; want only user-1 kept", profile("user-1"), profile("user-2"))
	}
}

// ADR-20261220100138 §4 on Postgres: every subject query filters by a
// "profile.<key>" match through identity links, the series breaks down by
// profile, entries carry the user's profile, and account and exposure
// queries read no profile.
func TestPg_AnalyticsProfileQueries(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "profile-queries-pg")
	s, ctx := f.s, f.ctx
	a := f.tenant("a")
	now := time.Now().UTC().Truncate(time.Second)
	h := time.Hour
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	hash := func(v string) []byte { return state.AnalyticsSubjectHash(f.env, v) }
	ev := func(name string, ago time.Duration, subject string) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: a, Name: name, At: now.Add(-ago), Subject: subject, Properties: map[string]string{"page": "home"}}
	}
	if _, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 10,
		Events: []state.FlagConversionEvent{
			ev("landing", 6*h, "anon-1"), ev("signup", 5*h, "user-1"), ev("return", 2*h, "anon-1"),
			ev("landing", 6*h, "user-2"), ev("signup", 5*h, "user-2"), ev("return", 2*h, "user-2"),
			ev("landing", 6*h, "user-3"),
		}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkAnalyticsSubjects(ctx, f.env, []state.AnalyticsSubjectLink{
		{AnonymousHash: hash("anon-1"), SubjectHash: hash("user-1"), Source: state.AnalyticsSourceServer, At: now}}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyAnalyticsProfiles(ctx, f.env, []state.AnalyticsProfileUpdate{
		{SubjectHash: hash("user-1"), Set: map[string]string{"plan": "pro"}, Create: true, At: now},
		{SubjectHash: hash("user-2"), Set: map[string]string{"plan": "free"}, Create: true, At: now},
	}, state.AnalyticsProfileLimits{MaxProfiles: 10, MaxProperties: 10, MaxKeys: 10}); err != nil {
		t.Fatal(err)
	}
	subject := state.AnalyticsUnitSubject
	match := func(name string, props map[string]string) state.AnalyticsMatch {
		return state.AnalyticsMatch{EnvironmentID: f.env, Name: name, From: now.Add(-24 * h), Until: now, Properties: props}
	}
	pro := map[string]string{"profile.plan": "pro", "page": "home"}

	rows, err := s.AnalyticsEventSeries(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: match("landing", nil), Bucket: 24 * h, Unit: subject,
		ByKind: "profile", ByKey: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	units := map[string]int64{}
	for _, r := range rows {
		units[r.Breakdown] += r.Units
	}
	if !maps.Equal(units, map[string]int64{"pro": 1, "free": 1, "(none)": 1}) {
		t.Fatalf("series by profile = %v; want anon-1 under user-1's plan", units)
	}
	for unit, want := range map[string]int64{subject: 1, state.AnalyticsUnitCustomer: 0, state.AnalyticsUnitExposureSubject: 0} {
		rows, err := s.AnalyticsEventSeries(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: match("landing", pro), Bucket: 24 * h, Unit: unit})
		var got int64
		for _, r := range rows {
			got += r.Units
		}
		if err != nil || got != want {
			t.Fatalf("%s series where profile.plan=pro = %d units, %v; want %d", unit, got, err, want)
		}
	}
	keys, err := s.AnalyticsEventPropertyKeys(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: match("landing", pro), Unit: subject})
	if err != nil || len(keys) != 1 || keys[0] != "page" {
		t.Fatalf("property keys = %v, %v; want the event's keys only", keys, err)
	}
	series, err := s.AnalyticsEventPropertySeries(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: match("landing", pro), Bucket: 24 * h, Unit: subject}, "page", nil, 5)
	if err != nil || len(series) != 2 || series[0].Units != 1 || series[1].Units != 1 {
		t.Fatalf("property series = %+v, %v; want overall and home, one user each", series, err)
	}

	entries, err := s.AnalyticsEntries(ctx, match("landing", nil), subject, 10)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	plans := map[string]string{}
	for _, e := range entries {
		plans[e.Unit.Key()] = e.Properties["profile.plan"]
	}
	user := state.AnalyticsUnitRef{SubjectHash: hash("user-1")}
	other := state.AnalyticsUnitRef{SubjectHash: hash("user-2")}
	if plans[user.Key()] != "pro" || plans[other.Key()] != "free" {
		t.Fatalf("entry profiles = %v", plans)
	}
	if entries, err = s.AnalyticsEntries(ctx, match("landing", pro), subject, 10); err != nil || len(entries) != 1 || entries[0].Unit.Key() != user.Key() {
		t.Fatalf("entries where profile.plan=pro = %+v, %v; want user-1", entries, err)
	}
	steps := []state.AnalyticsStep{{Unit: user, After: now.Add(-7 * h), Deadline: now}, {Unit: other, After: now.Add(-7 * h), Deadline: now}}
	next, err := s.AnalyticsNextSteps(ctx, match("signup", pro), subject, steps)
	if _, ok := next[user.Key()]; err != nil || len(next) != 1 || !ok {
		t.Fatalf("next steps where profile.plan=pro = %v, %v; want user-1", next, err)
	}
	cohort := now.Add(-6 * h)
	returns, err := s.AnalyticsReturns(ctx, match("return", pro), subject,
		[]state.AnalyticsCohortUnit{{Unit: user, FirstAt: cohort, Cohort: cohort}, {Unit: other, FirstAt: cohort, Cohort: cohort}}, h, 12)
	if err != nil || len(returns) != 1 || returns[0].Units != 1 {
		t.Fatalf("returns where profile.plan=pro = %+v, %v; want user-1 through anon-1", returns, err)
	}
}
