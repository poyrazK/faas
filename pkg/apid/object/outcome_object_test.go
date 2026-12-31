// adr: 20261225110748
package object

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestOutcomeObject(t *testing.T) {
	written := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodHead {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Last-Modified", written.Format(http.TimeFormat))
		switch r.URL.Path {
		case "/physical/daily/26 dec.csv":
			w.Header().Set("Content-Length", "7")
		case "/physical/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/physical/deleted":
			w.Header().Set("X-Amz-Delete-Marker", "true")
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/physical/undated":
			w.Header().Del("Last-Modified")
			w.Header().Set("Content-Length", "7")
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer provider.Close()
	store, registry, bucket, _ := receiptRecoveryFixture(t, provider.URL)
	service := &Service{Host: &storageControlHost{store: store, registry: registry, enabled: true}}
	find := func(app, name, key string) (int64, time.Time, error) {
		found, err := service.OutcomeObject(t.Context(), bucket.AccountID, app, name, key)
		if found == nil {
			return -1, time.Time{}, err
		}
		return found.SizeBytes, found.WrittenAt, err
	}
	if size, at, err := find(bucket.AppID, "assets", "daily/26 dec.csv"); size != 7 || !at.Equal(written) || err != nil {
		t.Fatalf("%d bytes at %s, %v", size, at, err)
	}
	for _, key := range []string{"missing", "deleted"} {
		if size, _, err := find(bucket.AppID, "assets", key); size != -1 || err != nil {
			t.Errorf("%s: %d bytes, %v", key, size, err)
		}
	}
	for _, key := range []string{"undated", "forbidden"} {
		if size, _, err := find(bucket.AppID, "assets", key); size != -1 || !errors.Is(err, objectstorage.ErrUnavailable) {
			t.Errorf("%s: %d bytes, %v", key, size, err)
		}
	}
	sent := requests.Load()
	if _, _, err := find(bucket.AppID, "other", "missing"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("another bucket: %v", err)
	}
	if _, _, err := find("another-app", "assets", "missing"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("another app's bucket: %v", err)
	}
	if _, _, err := find(bucket.AppID, "assets", "../x"); !errors.Is(err, objectstorage.ErrInvalid) {
		t.Errorf("a key outside the bucket: %v", err)
	}
	if requests.Load() != sent {
		t.Error("a refused lookup reached the provider")
	}
}
