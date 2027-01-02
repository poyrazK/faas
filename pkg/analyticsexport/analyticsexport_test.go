package analyticsexport_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/analyticsexport"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

type fakeStore struct {
	mu      sync.Mutex
	rows    []state.AnalyticsExportRow
	due     []state.AnalyticsExportDestination
	settled []state.AnalyticsExportSettle
}

func (f *fakeStore) ExportAnalyticsEvents(_ context.Context, q state.AnalyticsExportQuery) ([]state.AnalyticsExportRow, error) {
	var out []state.AnalyticsExportRow
	for _, r := range f.rows {
		if r.ID > q.AfterID && !r.At.Before(q.From) && r.At.Before(q.Until) && len(out) < q.Limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStore) ClaimAnalyticsExportDestinations(context.Context, time.Time, time.Duration, int) ([]state.AnalyticsExportDestination, error) {
	due := f.due
	f.due = nil
	return due, nil
}

func (f *fakeStore) SettleAnalyticsExportDestination(_ context.Context, in state.AnalyticsExportSettle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settled = append(f.settled, in)
	return nil
}

func seal(t *testing.T, secret string) ([]byte, *agekey.Identity) {
	t.Helper()
	id, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secretbox.SealBytesTo([]*agekey.Recipient{id.Recipient()}, analyticsexport.SealNamespace, []byte(secret), 1024)
	if err != nil {
		t.Fatal(err)
	}
	return sealed, id
}

func events(day time.Time, n int) []state.AnalyticsExportRow {
	out := make([]state.AnalyticsExportRow, n)
	for i := range out {
		out[i] = state.AnalyticsExportRow{ID: int64(i + 1), Name: "order_completed", At: day.Add(time.Duration(i) * time.Minute), Source: "app"}
	}
	return out
}

// ADR 20261205221000 §5: a bucket gets the last complete UTC day as gzipped
// NDJSON files of at most FileRows rows, then waits for the next day.
func TestBucketExportWritesCompleteDays(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	yesterday := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	through := yesterday.AddDate(0, 0, -1)
	sealed, id := seal(t, "bucket-secret")
	store := &fakeStore{rows: append(events(yesterday, 5), state.AnalyticsExportRow{ID: 99, Name: "today", At: now.Add(-time.Hour)}),
		due: []state.AnalyticsExportDestination{{ID: "d1", EnvironmentID: "env", Kind: state.AnalyticsExportBucket, SecretSealed: sealed,
			ExportedThroughDay: &through, Config: map[string]string{"bucket": "b", "prefix": "exports", "environment": "production"}}}}
	put := map[string][]byte{}
	r := &analyticsexport.Runner{Store: store, Now: func() time.Time { return now }, FileRows: 2, PageRows: 3,
		Identities: func() []*agekey.Identity { return []*agekey.Identity{id} },
		Put: func(_ context.Context, cfg analyticsexport.BucketConfig, key string, body []byte) error {
			if cfg.SecretAccessKey != "bucket-secret" {
				t.Errorf("secret = %q", cfg.SecretAccessKey)
			}
			put[key] = body
			return nil
		}}
	r.Pass(context.Background())

	if len(put) != 3 {
		t.Fatalf("files = %d %v; want 3 (2+2+1 rows)", len(put), keys(put))
	}
	lines := 0
	for k, body := range put {
		if !strings.HasPrefix(k, "exports/environment=production/date=2026-12-04/events-") {
			t.Errorf("key = %s", k)
		}
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(zr)
		for sc.Scan() {
			var ev map[string]any
			if err := json.Unmarshal(sc.Bytes(), &ev); err != nil || ev["name"] != "order_completed" {
				t.Errorf("line %s: %v", sc.Text(), err)
			}
			lines++
		}
	}
	if lines != 5 {
		t.Fatalf("lines = %d; want 5, none from today", lines)
	}
	s := store.settled[0]
	if !s.Succeeded || s.ExportedThroughDay == nil || !s.ExportedThroughDay.Equal(yesterday) || !s.NextAttemptAt.After(now) {
		t.Fatalf("settle = %+v; want through 2026-12-04, next tomorrow", s)
	}
}

// A failed upload keeps the day and retries later with the error.
func TestBucketExportFailureRetries(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	sealed, id := seal(t, "s")
	store := &fakeStore{rows: events(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), 1),
		due: []state.AnalyticsExportDestination{{ID: "d1", Kind: state.AnalyticsExportBucket, SecretSealed: sealed, Config: map[string]string{}}}}
	r := &analyticsexport.Runner{Store: store, Now: func() time.Time { return now },
		Identities: func() []*agekey.Identity { return []*agekey.Identity{id} },
		Put:        func(context.Context, analyticsexport.BucketConfig, string, []byte) error { return io.ErrUnexpectedEOF }}
	r.Pass(context.Background())
	s := store.settled[0]
	if s.Succeeded || s.ExportedThroughDay != nil || s.LastError == "" || !s.NextAttemptAt.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("settle = %+v; want a failure retried in 30 minutes", s)
	}
}

// ADR 20261205221000 §5: a webhook gets signed batches after its cursor.
func TestWebhookExportSendsSignedBatches(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	sealed, id := seal(t, "whsec_test")
	var (
		mu      sync.Mutex
		batches [][]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts := r.Header.Get("X-Faas-Webhook-Timestamp")
		var unix int64
		_ = json.Unmarshal([]byte(ts), &unix)
		if err := webhookout.NewSigner([]byte("whsec_test")).Verify(unix, r.Header.Get("X-Faas-Delivery-Id"), body, strings.TrimPrefix(r.Header.Get("X-Faas-Webhook-Signature"), "sha256=")); err != nil {
			t.Errorf("signature: %v", err)
		}
		var evt struct {
			Payload struct {
				Events []any `json:"events"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(body, &evt)
		mu.Lock()
		batches = append(batches, evt.Payload.Events)
		mu.Unlock()
	}))
	defer srv.Close()
	store := &fakeStore{rows: events(now.Add(-time.Hour), 5),
		due: []state.AnalyticsExportDestination{{ID: "d1", Kind: state.AnalyticsExportWebhook, SecretSealed: sealed, CursorEventID: 1,
			Config: map[string]string{"url": srv.URL, "environment": "production"}}}}
	r := &analyticsexport.Runner{Store: store, Now: func() time.Time { return now }, BatchRows: 3, HTTPClient: srv.Client(),
		Identities: func() []*agekey.Identity { return []*agekey.Identity{id} }}
	r.Pass(context.Background())
	if len(batches) != 2 || len(batches[0]) != 3 || len(batches[1]) != 1 {
		t.Fatalf("batches = %v; want 3 then 1 events after the cursor", batches)
	}
	if s := store.settled[0]; !s.Succeeded || s.CursorEventID != 5 {
		t.Fatalf("settle = %+v; want cursor 5", s)
	}

	// ADR-20270101182500 §5: imported history is passed over, and a long run
	// of it does not hold back the live event behind it.
	store.rows = events(now.Add(-2*time.Hour), 90)
	for i := range store.rows[:89] {
		store.rows[i].Source = state.AnalyticsSourceImport
	}
	store.settled, batches = nil, nil
	store.due = []state.AnalyticsExportDestination{{ID: "d1", Kind: state.AnalyticsExportWebhook, SecretSealed: sealed, CursorEventID: 1,
		Config: map[string]string{"url": srv.URL, "environment": "production"}}}
	r.PageRows = 20
	r.Pass(context.Background())
	if len(batches) != 1 || len(batches[0]) != 1 || store.settled[0].CursorEventID != 90 {
		t.Fatalf("batches = %v, settle = %+v; want only the live event", batches, store.settled)
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
