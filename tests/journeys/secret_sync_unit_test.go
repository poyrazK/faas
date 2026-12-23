// adr: 20261218082208
package journeys

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/secretsync"
)

func TestHarnessDopplerConfig(t *testing.T) {
	status := http.StatusOK
	var method, uri, auth string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, uri, auth, body = r.Method, r.URL.RequestURI(), r.Header.Get("Authorization"), nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"secrets":{"E2E_A":{"raw":"plaintext"}}}`))
	}))
	defer srv.Close()
	d, err := newDopplerConfig("doppler:shop/ci", "dp.st.write")
	if err != nil {
		t.Fatal(err)
	}
	d.base = srv.URL
	if err := d.set(map[string]string{"E2E_A": "v"}); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || uri != "/v3/configs/config/secrets" || auth != "Bearer dp.st.write" ||
		str(body, "project") != "shop" || str(body, "config") != "ci" || str(body, "secrets.E2E_A") != "v" {
		t.Errorf("set sent %s %s %v", method, uri, body)
	}
	status = http.StatusForbidden
	if err := d.remove("E2E_A"); err == nil || strings.Contains(err.Error(), "plaintext") {
		t.Errorf("refused remove = %v; want an error without the response body", err)
	}
	if method != http.MethodDelete || uri != "/v3/configs/config/secret?config=ci&name=E2E_A&project=shop" {
		t.Errorf("remove sent %s %s", method, uri)
	}
	for _, source := range []string{"", "shop/ci", "doppler:shop", "doppler:/ci", "op://a/b"} {
		if _, err := newDopplerConfig(source, "t"); err == nil {
			t.Errorf("source %q accepted", source)
		}
	}
}

// The journey signs webhooks itself; this holds it to the server's check.
func TestHarnessSyncWebhookSignature(t *testing.T) {
	verified := false
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		verified = secretsync.VerifyDopplerSignature("s3cret", body, r.Header.Get("X-Doppler-Signature"))
	}))
	defer srv.Close()
	if r := callSyncWebhook(srv.URL, "s3cret"); r.status != http.StatusOK || !verified {
		t.Errorf("signed call = %s, verified = %v", r, verified)
	}
	if callSyncWebhook(srv.URL, "other"); verified {
		t.Error("a call signed with another secret verified")
	}
}
