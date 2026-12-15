package bindingprobe

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

func TestRestoredObjectRead(t *testing.T) {
	const key, data = "restored/résumé + numbers.txt", "private object body"
	sum := sha256.Sum256([]byte(data))
	for _, tc := range []struct {
		code   string
		status int
		body   string
	}{
		{"verified", http.StatusOK, data},
		{"access_denied", http.StatusForbidden, "<Error><Code>AccessDenied</Code><Message>private provider detail</Message></Error>"},
		{"object_missing", http.StatusNotFound, "<Error><Code>NoSuchKey</Code></Error>"},
		{"checksum_mismatch", http.StatusOK, "modified"},
		{"object_too_large", http.StatusOK, strings.Repeat("x", int(objectreadprobe.MaxBytes)+1)},
		{"read_failed", http.StatusPartialContent, data},
		{"read_failed", http.StatusTemporaryRedirect, ""},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.code, tc.status), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/private-bucket/"+key || r.URL.Query().Get("x-id") != "GetObject" ||
					!strings.Contains(r.Header.Get("Authorization"), "Credential=private-access-key/") {
					t.Errorf("unexpected S3 operation: %s %s", r.Method, r.URL)
				}
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/unexpected")
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			spec := objectreadprobe.Spec{
				Prefix: "ASSETS", Endpoint: server.URL, Region: "eu-test-1", Bucket: "private-bucket",
				Key: key, SHA256: base64.StdEncoding.EncodeToString(sum[:]),
			}
			observation := &objectStorageTransport{base: server.Client().Transport}
			client := objectStorageProbeClient(spec.Endpoint, spec.Region, "private-access-key", "private-secret-key", observation)
			report := readRestoredObject(t.Context(), client, observation, spec, api.ObjectStorageReadProbeReport{Prefix: spec.Prefix})
			if report.Code != tc.code || report.Passed != (tc.code == "verified") || requests.Load() != 1 {
				t.Fatalf("report=%+v requests=%d", report, requests.Load())
			}
			if report.Passed && (report.Bytes != int64(len(data)) || report.SHA256 != spec.SHA256) {
				t.Fatalf("unexpected verification evidence: %+v", report)
			}
			raw, _ := json.Marshal(report)
			if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "restored/") {
				t.Fatalf("report included private data: %s", raw)
			}
		})
	}
}

func TestRestoredObjectRejectsWrongDestination(t *testing.T) {
	spec := objectreadprobe.Spec{
		Prefix: "ASSETS", Endpoint: "https://target.invalid", Region: "eu-test-1",
		Bucket: "private-bucket", Key: "restored/object",
	}
	for _, variable := range []string{"ASSETS_ENDPOINT", "ASSETS_REGION", "ASSETS_BUCKET"} {
		env := objectStorageTestEnv(spec.Endpoint)
		env[variable] += "-different"
		report := ObjectStorageRead(t.Context(), spec, func(key string) string { return env[key] })
		if report.Passed || report.Code != "wrong_bucket" {
			t.Fatalf("%s: unexpected report: %+v", variable, report)
		}
	}
}
