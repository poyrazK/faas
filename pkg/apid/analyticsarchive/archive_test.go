package analyticsarchive_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
	failPut bool
}

func (f *fakeObjects) PutObject(_ context.Context, key, _ string, r io.Reader, size int64) error {
	if f.failPut {
		return errors.New("bucket down")
	}
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return errors.New("short body")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = b
	return nil
}

func (f *fakeObjects) OpenObject(_ context.Context, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	if !ok {
		return nil, errors.New("no such key")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (f *fakeObjects) ListObjectKeys(_ context.Context, prefix, _ string, _ int) ([]string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, "", nil
}

func (f *fakeObjects) DeleteObject(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, key)
	return nil
}

type fixture struct {
	ctx      context.Context
	store    *state.MemStore
	objects  *fakeObjects
	identity *agekey.Identity
	scope    state.FeatureFlagScope
	customer string
	now      time.Time
}

func newFixture(t *testing.T, plan api.Plan) fixture {
	t.Helper()
	ctx := context.Background()
	s := state.NewMemStore()
	acct, err := s.CreateAccount(ctx, "owner@example.com", plan)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	env, err := s.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	tn, _, err := s.CreatePlatformTenant(ctx, acct.ID, "buyer", "Buyer", 100)
	if err != nil {
		t.Fatal(err)
	}
	id, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return fixture{ctx: ctx, store: s, objects: &fakeObjects{objects: map[string][]byte{}}, identity: id, customer: tn.ID,
		scope: state.FeatureFlagScope{AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID},
		now:   time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
}

func (f fixture) track(t *testing.T, events ...state.FlagConversionEvent) {
	t.Helper()
	res, err := f.store.IngestFlagEvents(f.ctx, state.FlagEventIngest{Scope: f.scope, Quota: 1_000_000, MaxNames: 100, Now: f.now,
		Events: events, Analytics: true, MaxPropertyKeys: api.AnalyticsPropertyKeysMaxPerEnvironment})
	if err != nil || res.Accepted != len(events) {
		t.Fatalf("ingest = %+v, %v", res, err)
	}
}

func (f fixture) archiver() analyticsarchive.Archiver {
	return analyticsarchive.Archiver{Store: f.store, Events: f.store, Objects: f.objects,
		Recipients: func() ([]age.Recipient, error) { return []age.Recipient{f.identity.Recipient()}, nil }}
}

func (f fixture) reader() analyticsarchive.Reader {
	return analyticsarchive.Reader{Objects: f.objects, Identities: func() []age.Identity { return []age.Identity{f.identity} }}
}

func retention() map[string]int {
	out := map[string]int{}
	for _, p := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		out[string(p)] = p.AnalyticsRetentionDays()
	}
	return out
}

var grace = api.AnalyticsArchiveDeleteGrace + time.Minute

func TestColdPlansAreThoseRetainedPastTheHotWindow(t *testing.T) {
	got := analyticsarchive.ColdPlans(retention())
	if len(got) != 1 || got[0] != string(api.PlanScale) {
		t.Fatalf("cold plans = %v; want only scale", got)
	}
}

// ADR 20261208165344 §2: an old day is sealed to the bucket and summarized;
// its raw events stay through the delete grace, then go; hot days stay;
// the part opens with the account identity and pages by id.
func TestArchiveMovesOldDaysToTheBucket(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	old := api.AnalyticsHotStart(f.now).AddDate(0, 0, -3).Add(5 * time.Hour)
	f.track(t,
		state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: old, Value: 1},
		state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: old.Add(time.Minute), Value: 2, Properties: map[string]string{"plan": "pro"}},
		state.FlagConversionEvent{CustomerID: f.customer, Name: "order_completed", At: old.Add(2 * time.Minute), Value: 1200},
		state.FlagConversionEvent{CustomerID: f.customer, Name: "signup", At: f.now.Add(-time.Hour)},
	)
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil {
		t.Fatal(err)
	}
	day := state.AnalyticsDay(old)
	prefix := analyticsarchive.DayPrefix(f.scope.AccountID, f.scope.EnvironmentID, day)
	key := analyticsarchive.PartKey(prefix, 0)
	if !strings.HasPrefix(key, "faas-analytics/"+f.scope.AccountID+"/"+f.scope.EnvironmentID+"/") || !strings.HasSuffix(key, "/part-00000.ndjson.gz.age") {
		t.Fatalf("key = %q", key)
	}
	body := f.objects.objects[key]
	if len(body) == 0 || bytes.Contains(body, []byte("signup")) || len(f.objects.objects) != 1 {
		t.Fatalf("objects = %d, part = %d bytes; want one sealed part", len(f.objects.objects), len(body))
	}
	if _, err := gzip.NewReader(bytes.NewReader(body)); err == nil {
		t.Fatal("part is plain gzip; want age-sealed")
	}
	d, ok, err := f.store.AnalyticsArchiveDay(f.ctx, f.scope.EnvironmentID, day)
	if err != nil || !ok || !d.Done || d.Parts != 1 || d.Events != 3 || d.Bytes != int64(len(body)) {
		t.Fatalf("archive day = %+v, %v, %v", d, ok, err)
	}
	sum, err := f.store.AnalyticsDailySeries(f.ctx, f.scope.EnvironmentID, "signup", day, day.AddDate(0, 0, 1))
	if err != nil || len(sum) != 1 || sum[0].Events != 2 || sum[0].Values != 3 || sum[0].Customers != 1 || sum[0].SubjectEvents != 0 {
		t.Fatalf("summary = %+v, %v", sum, err)
	}
	if n := f.rawCount(t); n != 4 {
		t.Fatalf("raw rows inside the delete grace = %d; want all 4", n)
	}
	if err := f.archiver().Run(f.ctx, f.now.Add(grace), retention()); err != nil {
		t.Fatal(err)
	}
	if n := f.rawCount(t); n != 1 {
		t.Fatalf("raw rows after the grace = %d; want only the hot one", n)
	}

	from, until := day, day.AddDate(0, 0, 1)
	page, err := f.reader().ReadPart(f.ctx, key, 0, "", from, until, 2)
	if err != nil || len(page.Rows) != 2 || !page.More || page.Rows[0].ID >= page.Rows[1].ID || page.Rows[1].Properties["plan"] != "pro" {
		t.Fatalf("page 1 = %+v, %v", page, err)
	}
	page, err = f.reader().ReadPart(f.ctx, key, page.Rows[1].ID, "", from, until, 2)
	if err != nil || len(page.Rows) != 1 || page.More || page.Rows[0].Name != "order_completed" || page.Rows[0].Value != 1200 {
		t.Fatalf("page 2 = %+v, %v", page, err)
	}
	other, _ := agekey.GenerateClassicIdentity()
	if _, err := (analyticsarchive.Reader{Objects: f.objects, Identities: func() []age.Identity { return []age.Identity{other} }}).
		ReadPart(f.ctx, key, 0, "", from, until, 10); err == nil {
		t.Fatal("another identity opened the archive")
	}
}

// ADR 20261208165344 §2: a plan without a cold tier is never archived, and a
// failed upload keeps the day's raw events for a later pass.
func TestArchiveKeepsRawEventsWhenNotArchived(t *testing.T) {
	pro := newFixture(t, api.PlanPro)
	pro.track(t, state.FlagConversionEvent{CustomerID: pro.customer, Name: "signup", At: pro.now.Add(-time.Hour)})
	if err := pro.archiver().Run(pro.ctx, pro.now.AddDate(0, 0, api.AnalyticsHotDays+2), retention()); err != nil || len(pro.objects.objects) != 0 {
		t.Fatalf("pro pass = %v, %d objects; want none", err, len(pro.objects.objects))
	}

	f := newFixture(t, api.PlanScale)
	day := f.oldDay(t, 1)
	f.objects.failPut = true
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := f.store.AnalyticsArchiveDay(f.ctx, f.scope.EnvironmentID, day); d.Done {
		t.Fatal("a failed upload marked the day done")
	}
	if f.rawCount(t) != 1 {
		t.Fatal("a failed upload lost raw events")
	}
	f.objects.failPut = false
	if err := f.archiver().Run(f.ctx, f.now.Add(analyticsarchive.ClaimStale+time.Minute), retention()); err != nil || len(f.objects.objects) != 1 {
		t.Fatalf("retry = %v, %d objects", err, len(f.objects.objects))
	}
}

// ADR 20261208165344 §2: archived days go with their plan's retention, and
// account erasure deletes the account's prefix only.
func TestArchiveExpiresAndErases(t *testing.T) {
	f := newFixture(t, api.PlanScale)
	old := f.oldDay(t, 1)
	if err := f.archiver().Run(f.ctx, f.now, retention()); err != nil || len(f.objects.objects) != 1 {
		t.Fatalf("archive = %v, %d objects", err, len(f.objects.objects))
	}
	later := f.now.AddDate(0, 0, api.Plan(api.PlanScale).AnalyticsRetentionDays())
	// The retention sweep removes the day's raw events before the pass.
	if _, err := f.store.SweepAnalyticsEvents(f.ctx, later, retention(), 1000, 10); err != nil {
		t.Fatal(err)
	}
	if err := f.archiver().Run(f.ctx, later, retention()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.store.AnalyticsArchiveDay(f.ctx, f.scope.EnvironmentID, old); ok {
		t.Fatal("expired day still recorded")
	}
	for k := range f.objects.objects {
		if strings.Contains(k, old.Format("2006/01/02")) {
			t.Fatalf("expired part %s still stored", k)
		}
	}

	f.objects.objects = map[string][]byte{
		analyticsarchive.PartKey(analyticsarchive.DayPrefix(f.scope.AccountID, "env", old), 0): []byte("x"),
		analyticsarchive.PartKey(analyticsarchive.DayPrefix("someone-else", "env", old), 0):    []byte("y"),
	}
	n, err := analyticsarchive.EraseAccount(f.ctx, f.objects, f.scope.AccountID)
	if err != nil || n != 1 || len(f.objects.objects) != 1 {
		t.Fatalf("erase = %d, %v, left %v", n, err, f.objects.objects)
	}
}
