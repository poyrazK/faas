// adr: 20261208152756 — the object-storage probe checks a keyless binding as
// an SDK would: a credential from the guest's loopback endpoint, then a
// signed listing with it.
package bindingprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestObjectStorageProbesAKeylessBinding(t *testing.T) {
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=GRGWkeyless/") || r.Header.Get("X-Amz-Security-Token") != "token-1" {
			t.Errorf("listing not signed with the issued credential: %q %q", r.Header.Get("Authorization"), r.Header.Get("X-Amz-Security-Token"))
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>private-bucket</Name></ListBucketResult>`)
	}))
	defer s3.Close()
	status := http.StatusOK
	credentials := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != api.WorkloadObjectCredentialsPath || r.URL.Query().Get("bucket") != "private-bucket" {
			t.Errorf("credential request %s", r.URL)
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessKeyId": "GRGWkeyless", "SecretAccessKey": "secret", "Token": "token-1",
			"Expiration": time.Now().Add(30 * time.Minute)})
	}))
	defer credentials.Close()
	host := strings.TrimPrefix(credentials.URL, "http://")
	keylessCredentialsHost = host
	t.Cleanup(func() { keylessCredentialsHost = "127.0.0.1:2773" })
	env := map[string]string{
		"ASSETS_ENDPOINT": s3.URL, "ASSETS_REGION": "eu-test-1", "ASSETS_BUCKET": "private-bucket", "ASSETS_ADDRESSING_STYLE": "path",
		"ASSETS_CREDENTIALS_URI": "http://" + host + api.WorkloadObjectCredentialsPath + "?bucket=private-bucket",
	}
	getenv := func(key string) string { return env[key] }

	if report := ObjectStorage(context.Background(), "ASSETS", getenv); !report.Passed() || !strings.Contains(report.Environment.Detail, "keyless") {
		t.Fatalf("keyless probe: %+v", report)
	}
	status = http.StatusForbidden
	if report := ObjectStorage(context.Background(), "ASSETS", getenv); report.Passed() || report.Authorization.Status != "failed" {
		t.Fatalf("refused credential: %+v", report)
	}
	// Only the guest's own endpoint is trusted with the probe's request.
	env["ASSETS_CREDENTIALS_URI"] = "http://203.0.113.9" + api.WorkloadObjectCredentialsPath
	if report := ObjectStorage(context.Background(), "ASSETS", getenv); report.Passed() || report.Authorization.Status != "failed" {
		t.Fatalf("foreign credentials URL: %+v", report)
	}
}
