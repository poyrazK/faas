package s3gateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type jobArtifactTestMeter struct {
	state.ObjectStorageProviderUsageStore
	bytes int64
}

func (*jobArtifactTestMeter) RecordObjectStorageProviderRequest(context.Context, string, time.Time) error {
	return nil
}
func (*jobArtifactTestMeter) ReserveObjectStorageGatewayRequest(context.Context, string, time.Time, api.ObjectStoragePolicy) error {
	return nil
}
func (m *jobArtifactTestMeter) ReserveObjectStorageGatewayEgress(_ context.Context, _ string, n int64, _ time.Time, _ api.ObjectStoragePolicy) error {
	if m.bytes+n > 3 {
		return state.ErrObjectBudget
	}
	m.bytes += n
	return nil
}

func TestGatewayJobArtifactMetersOnlyMatchingBytes(t *testing.T) {
	payload := "abc"
	calls := 0
	h, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Fatal("provider read did not request identity bytes")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), ContentLength: int64(len(payload)), Body: io.NopCloser(strings.NewReader(payload)), Request: r}, nil
	})
	meter := &jobArtifactTestMeter{}
	h.requestMetrics = meter
	h.registry.Accounting.AccountingMode = api.ObjectStorageGatewaySafetyV1
	req := api.ObjectSignRequest{Method: http.MethodGet, Key: "file.txt", ExpiresIn: 60}
	store.credential.URL = &state.ObjectURLCapability{Request: req, ExpiresAt: h.now().Add(time.Minute),
		JobArtifact: &state.ObjectURLJobArtifact{SizeBytes: 3, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))},
	}
	signed, err := objectstorage.PresignPublicObject(t.Context(), "https://s3.gregale.dev", "us-east-1", "assets", testAccess, testSecret, objectstorage.SignRequest(req), h.now())
	if err != nil {
		t.Fatal(err)
	}
	send := func(rangeHeader string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, signed.URL, nil)
		if rangeHeader != "" {
			r.Header.Set("Range", rangeHeader)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send("bytes=0-1"); w.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("partial request reached provider: status=%d calls=%d", w.Code, calls)
	}
	for _, replacement := range []string{"xyz", "larger payload"} {
		payload = replacement
		if w := send(""); w.Code != http.StatusPreconditionFailed || strings.Contains(w.Body.String(), replacement) || meter.bytes != 0 {
			t.Fatalf("replacement accepted/metered: status=%d bytes=%d", w.Code, meter.bytes)
		}
	}
	payload = "abc"
	if w := send(""); w.Code != http.StatusOK || w.Body.String() != payload || meter.bytes != 3 || w.Header().Get("Cache-Control") != "private, no-store, no-transform" {
		t.Fatalf("match not delivered once: status=%d body=%q bytes=%d", w.Code, w.Body.String(), meter.bytes)
	}
	if w := send(""); w.Code != http.StatusPaymentRequired || meter.bytes != 3 {
		t.Fatalf("budget refusal: status=%d bytes=%d", w.Code, meter.bytes)
	}
}
