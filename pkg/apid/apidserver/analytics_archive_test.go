package apidserver_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

type coldTierBucket struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (b *coldTierBucket) PutObject(_ context.Context, key, _ string, r io.Reader, _ int64) error {
	body, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objects[key] = body
	return nil
}

func (b *coldTierBucket) OpenObject(_ context.Context, key string) (io.ReadCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	body, ok := b.objects[key]
	if !ok {
		return nil, errors.New("no such key")
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}

func (b *coldTierBucket) ListObjectKeys(_ context.Context, prefix, _ string, _ int) ([]string, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var keys []string
	for k := range b.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, "", nil
}

func (b *coldTierBucket) DeleteObject(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.objects, key)
	return nil
}

// ADR 20261208165344: a Scale day past the hot window moves to the bucket
// sealed to the account domain; the download reads it back before newer
// days, event charts read its summary, and funnels refuse to reach it.
func TestAnalyticsColdTier(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanScale)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	prevRecipient, prevIDs := *apidserver.SetSecretRecipient, *apidserver.MfaIdentities
	t.Cleanup(func() { *apidserver.SetSecretRecipient, *apidserver.MfaIdentities = prevRecipient, prevIDs })
	*apidserver.SetSecretRecipient = func() *agekey.Recipient { return identity.Recipient() }
	*apidserver.MfaIdentities = func() []*agekey.Identity { return []*agekey.Identity{identity} }
	bucket := &coldTierBucket{objects: map[string][]byte{}}
	(*e.S()).SetAnalyticsArchiveForTest(bucket)

	ctx := context.Background()
	store := *e.Store()
	acct := (*e.Acct()).ID
	project, err := store.ProjectBySlug(ctx, acct, "flags-events")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := api.AnalyticsHotStart(now).AddDate(0, 0, -2).Add(time.Hour)
	ingest, ok := any(store).(interface {
		IngestFlagEvents(context.Context, state.FlagEventIngest) (state.FlagEventIngestResult, error)
	})
	if !ok {
		t.Fatal("store cannot ingest flag events")
	}
	events := []state.FlagConversionEvent{}
	for i := range 3 {
		events = append(events, state.FlagConversionEvent{CustomerID: customer, Name: "order_completed", At: old.Add(time.Duration(i) * time.Minute), Value: int64(i + 1)})
	}
	events = append(events, state.FlagConversionEvent{CustomerID: customer, Name: "order_completed", At: now.Add(-time.Hour), Value: 100})
	if res, err := ingest.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: state.FeatureFlagScope{AccountID: acct, ProjectID: project.ID, EnvironmentID: env.ID},
		Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 10, Events: events}); err != nil || res.Accepted != 4 {
		t.Fatalf("ingest = %+v, %v", res, err)
	}

	// The pass runs a minute back so the day counts as archived before the
	// downloads below start; raw rows stay in Postgres through the grace.
	apidserver.RunAnalyticsArchivePass(*e.S(), now.Add(-time.Minute))
	if len(bucket.objects) != 1 {
		t.Fatalf("archived objects = %d; want the old day", len(bucket.objects))
	}

	from := url.QueryEscape(old.Add(-time.Hour).Format(time.RFC3339))
	download := func(t *testing.T, cursor string) []api.AnalyticsExportEvent {
		t.Helper()
		res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/export?event=order_completed&from="+from+"&cursor="+url.QueryEscape(cursor), nil, nil)
		if res.Code != http.StatusOK || res.Header().Get(api.AnalyticsExportNextCursorHeader) != "" {
			t.Fatalf("export = %d %v %s", res.Code, res.Header(), res.Body.String())
		}
		var got []api.AnalyticsExportEvent
		sc := bufio.NewScanner(bytes.NewReader(res.Body.Bytes()))
		for sc.Scan() {
			var ev api.AnalyticsExportEvent
			if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
				t.Fatalf("line %q: %v", sc.Text(), err)
			}
			got = append(got, ev)
		}
		return got
	}
	got := download(t, "")
	if len(got) != 4 || got[0].Value != 1 || got[2].Value != 3 || got[3].Value != 100 || got[0].CustomerID != customer {
		t.Fatalf("download = %+v; want the 3 archived events then the hot one", got)
	}
	resumed := download(t, analyticsarchive.Cursor{Day: state.AnalyticsDay(old), AfterID: got[1].ID, Start: now.Truncate(time.Second)}.String())
	if len(resumed) != 2 || resumed[0].Value != 3 || resumed[1].Value != 100 {
		t.Fatalf("resumed download = %+v", resumed)
	}
	if res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/export?cursor=a-bad", nil, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor = %d; want 400", res.Code)
	}

	// A query covers at most api.AnalyticsQueryMaxDays, so the chart stops a
	// month after the archived day.
	until := url.QueryEscape(old.AddDate(0, 0, 30).Format(time.RFC3339))
	res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/events?event=order_completed&from="+from+"&until="+until, nil, nil)
	var series api.InsightEventSeries
	if err := json.Unmarshal(res.Body.Bytes(), &series); err != nil || res.Code != http.StatusOK {
		t.Fatalf("series = %d %s", res.Code, res.Body.String())
	}
	monthLater := old.AddDate(0, 0, 30)
	var archived int64
	for _, p := range series.Points {
		if p.Start.Equal(state.AnalyticsDay(old)) {
			archived = p.Events
		}
	}
	if archived != 3 {
		t.Fatalf("series = %+v; want the archived day's 3 events", series.Points)
	}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/events?event=order_completed&by=property:plan&from=" + from + "&until=" + until, nil},
		{http.MethodPost, "/funnel", api.InsightFunnelRequest{From: &old, Until: &monthLater, Steps: []api.InsightStepRequest{{Event: "order_completed"}, {Event: "order_refunded"}}}},
	} {
		res := e.Do(t, tc.method, analyticsSourcesBase+tc.path, tc.body, nil)
		if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "analytics_range_archived") {
			t.Fatalf("%s %s = %d %s; want analytics_range_archived", tc.method, tc.path, res.Code, res.Body.String())
		}
	}
}
