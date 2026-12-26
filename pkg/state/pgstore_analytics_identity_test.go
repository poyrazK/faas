//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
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

// ADR-20261220100138 §3 on Postgres: a browser event may have a subject and
// no customer. Subject queries read it; customer queries, cohorts, paths,
// the archived day's customer counts and experiments leave it out.
func TestPg_AnalyticsAnonymousVisitors(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "anonymous-pg")
	s, ctx := f.s, f.ctx
	a := f.tenant("a")
	h := time.Hour
	// Midday keeps the events in one UTC day for the archive summary.
	day := state.AnalyticsDay(time.Now()).AddDate(0, 0, -1)
	now := day.Add(12 * h)
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	in := state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 10,
		Source: state.AnalyticsSourceBrowser, Anonymous: true, AnonymousQuota: 500, Events: []state.FlagConversionEvent{
			{Name: "landing", Subject: "anon-1", At: now.Add(-3 * h), Value: 5, Properties: map[string]string{"page": "home"}},
			{Name: "landing", Subject: "user-1", CustomerID: a, At: now.Add(-2 * h), Value: 7},
			{Name: "landing", At: now.Add(-h)},
		}}
	// A visitor's event registers no property key, so a customer's does.
	setup := in
	setup.Events = []state.FlagConversionEvent{{Name: "setup", CustomerID: a, At: now.AddDate(0, 0, -5), Properties: map[string]string{"page": "x"}}}
	if res, err := s.IngestFlagEvents(ctx, setup); err != nil || res.Accepted != 1 {
		t.Fatalf("setup = %+v, %v", res, err)
	}
	if res, err := s.IngestFlagEvents(ctx, in); err != nil || res.Accepted != 2 || res.DroppedUnknownCustomer != 1 {
		t.Fatalf("ingest = %+v, %v; want 2 accepted, 1 without subject dropped", res, err)
	}
	match := state.AnalyticsMatch{EnvironmentID: f.env, Name: "landing", From: day, Until: now}
	for unit, want := range map[string]int64{state.AnalyticsUnitSubject: 2, state.AnalyticsUnitCustomer: 1} {
		q := state.AnalyticsSeriesQuery{AnalyticsMatch: match, Bucket: 24 * h, Unit: unit}
		rows, err := s.AnalyticsEventSeries(ctx, q)
		if err != nil || len(rows) != 1 || rows[0].Events != want || rows[0].Units != want {
			t.Errorf("%s series = %+v, %v; want %d", unit, rows, err, want)
		}
		keys, err := s.AnalyticsEventPropertyKeys(ctx, q)
		if err != nil || (len(keys) == 1) != (unit == state.AnalyticsUnitSubject) {
			t.Errorf("%s property keys = %v, %v", unit, keys, err)
		}
		props, err := s.AnalyticsEventPropertySeries(ctx, q, "page", nil, 5)
		if err != nil || len(props) == 0 || props[0].Events != want {
			t.Errorf("%s property series = %+v, %v; want %d overall", unit, props, err, want)
		}
		entries, err := s.AnalyticsEntries(ctx, match, unit, 10)
		if err != nil || int64(len(entries)) != want {
			t.Errorf("%s entries = %+v, %v; want %d", unit, entries, err, want)
		}
	}
	pair, err := s.CompareAnalyticsTrendEvents(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: match, Bucket: 24 * h}, "other")
	if err != nil || len(pair["landing"]) != 1 || pair["landing"][0].Events != 1 {
		t.Errorf("event pair = %+v, %v; want 1 customer event", pair, err)
	}
	accounts, err := s.AnalyticsEventAccountsPage(ctx, match, "", 10)
	if err != nil || accounts.TotalAccounts != 1 || accounts.Events != 1 || len(accounts.Accounts) != 1 {
		t.Errorf("event accounts = %+v, %v; want 1", accounts, err)
	}
	paths, err := s.AnalyticsEventPaths(ctx, state.AnalyticsEventPathsQuery{EnvironmentID: f.env, Event: "landing", From: day, Until: now, Window: h, Steps: 3, AnchorLimit: 10})
	if err != nil || paths.Anchors != 1 {
		t.Errorf("paths = %+v, %v; want 1 anchor", paths, err)
	}
	// Every event here is a browser event, and those never feed cohorts.
	if did, err := s.AnalyticsCohortDid(ctx, match, 1, 10); err != nil || len(did) != 0 {
		t.Errorf("cohort did = %v, %v; want nobody", did, err)
	}
	other := match
	other.Name = "other"
	if didNot, err := s.AnalyticsCohortDidNot(ctx, other, day, 10); err != nil || len(didNot) != 0 {
		t.Errorf("cohort did not = %v, %v; want nobody", didNot, err)
	}
	steps := []state.AnalyticsStep{{Unit: state.AnalyticsUnitRef{SubjectHash: state.AnalyticsSubjectHash(f.env, "anon-1")}, After: day, Deadline: now}}
	for unit, want := range map[string]int{state.AnalyticsUnitSubject: 1, state.AnalyticsUnitExposureSubject: 0} {
		if next, err := s.AnalyticsNextSteps(ctx, match, unit, steps); err != nil || len(next) != want {
			t.Errorf("%s next steps = %v, %v; want %d", unit, next, err, want)
		}
	}
	export, err := s.ExportAnalyticsEvents(ctx, state.AnalyticsExportQuery{EnvironmentID: f.env, From: day, Until: now, Limit: 10})
	if err != nil || len(export) != 2 || export[0].CustomerID != "" || export[0].SubjectHash == "" || export[1].CustomerID != a {
		t.Errorf("export = %+v, %v; want the visitor's event without a customer", export, err)
	}

	claim := "00000000-0000-4000-8000-000000000001"
	if ok, err := s.ClaimAnalyticsArchiveDay(ctx, state.AnalyticsArchivedDay{AccountID: f.acct, EnvironmentID: f.env, Day: day, ObjectKey: "faas-analytics/" + f.env + "/" + day.Format(time.DateOnly)}, claim, now, now.Add(-h)); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if ok, err := s.CompleteAnalyticsArchiveDay(ctx, state.AnalyticsArchiveCompletion{EnvironmentID: f.env, Day: day, ClaimID: claim, Parts: 1, Events: 2, Bytes: 1, At: now}); err != nil || !ok {
		t.Fatalf("complete = %v, %v", ok, err)
	}
	daily, err := s.AnalyticsDailySeries(ctx, f.env, "landing", day, day.AddDate(0, 0, 1))
	want := []state.AnalyticsDailyRow{{Day: day, Events: 1, Customers: 1, Subjects: 2, Values: 7, SubjectEvents: 2, SubjectValues: 12}}
	if err != nil || !reflect.DeepEqual(daily, want) {
		t.Errorf("daily = %+v, %v; want %+v", daily, err, want)
	}

	if _, err := f.pool.Exec(ctx, `UPDATE analytics_events SET source = 'server' WHERE customer_id IS NULL`); err == nil {
		t.Error("a server event without a customer was stored; want the CHECK to refuse it")
	}
}

// ADR-20261220100138 §3: anyone can copy a browser key, so visitors' events
// take only their part of the quota and register no names or property keys.
func TestPg_AnalyticsAnonymousVisitorBounds(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "anonymous-bounds-pg")
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	testAnonymousVisitorBounds(t, f.s, scope, f.tenant("a"))
}

func TestMem_AnalyticsAnonymousVisitorBounds(t *testing.T) {
	m := state.NewMemStore()
	acct, err := m.CreateAccount(context.Background(), "bounds@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := m.CreatePlatformTenant(context.Background(), acct.ID, "a", "A", 10)
	if err != nil {
		t.Fatal(err)
	}
	testAnonymousVisitorBounds(t, m, state.FeatureFlagScope{AccountID: acct.ID, ProjectID: "p", EnvironmentID: "e"}, tenant.ID)
}

func testAnonymousVisitorBounds(t *testing.T, s interface {
	state.FlagEventStore
	ExportAnalyticsEvents(context.Context, state.AnalyticsExportQuery) ([]state.AnalyticsExportRow, error)
}, scope state.FeatureFlagScope, customer string) {
	t.Helper()
	ctx, now := context.Background(), time.Now().UTC().Truncate(time.Second)
	event := func(name, customer string, props map[string]string) state.FlagConversionEvent {
		return state.FlagConversionEvent{Name: name, CustomerID: customer, Subject: "s", At: now.Add(-time.Hour), Properties: props}
	}
	ingest := func(step string, accepted, quota, names int, events ...state.FlagConversionEvent) {
		t.Helper()
		res, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 6, AnonymousQuota: 3, Anonymous: true, MaxNames: 2, MaxPropertyKeys: 2,
			Now: now, Analytics: true, Source: state.AnalyticsSourceBrowser, Events: events})
		if err != nil || res.Accepted != accepted || res.DroppedQuota != quota || res.DroppedNameLimit != names {
			t.Fatalf("%s = %+v, %v; want %d accepted, %d over quota, %d names", step, res, err, accepted, quota, names)
		}
	}
	ingest("visitor's new names", 0, 0, 3, event("junk_1", "", nil), event("junk_2", "", nil), event("junk_3", "", nil))
	// The visitor's event may use a name and key registered in its own batch.
	ingest("customer registers", 2, 0, 0,
		event("landing", "", map[string]string{"page": "home", "junk": "x"}), event("landing", customer, map[string]string{"page": "home"}))
	ingest("customer's second name and key", 1, 0, 0, event("order", customer, map[string]string{"sku": "1"}))
	ingest("visitors over their part", 2, 2, 0, event("landing", "", nil), event("landing", "", nil), event("landing", "", nil), event("landing", "", nil))
	ingest("customer keeps the rest", 1, 1, 0, event("landing", "", nil), event("order", customer, nil))
	ingest("whole quota used", 0, 2, 0, event("landing", "", nil), event("order", customer, nil))

	rows, err := s.ExportAnalyticsEvents(ctx, state.AnalyticsExportQuery{EnvironmentID: scope.EnvironmentID, From: now.Add(-2 * time.Hour), Until: now, Limit: 10})
	if err != nil || len(rows) != 6 {
		t.Fatalf("stored = %d, %v; want 6", len(rows), err)
	}
	keys := map[string]int{}
	for _, r := range rows {
		for k := range r.Properties {
			keys[k]++
		}
	}
	if !maps.Equal(keys, map[string]int{"page": 2, "sku": 1}) {
		t.Errorf("stored property keys = %v; want page twice and sku, never junk", keys)
	}
}
