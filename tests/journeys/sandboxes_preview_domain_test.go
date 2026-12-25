package journeys

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Sandbox previews on the account's own domain (ADR-20261225220552).
// GREGALE_E2E_PREVIEW_DOMAIN names a domain the account registered with its
// DNS records published: the records depend on the registration, so the test
// cannot create one.
func TestSandboxPreviewDomains(t *testing.T) {
	tg := needs(t, tierFull, true)
	domain := os.Getenv("GREGALE_E2E_PREVIEW_DOMAIN")
	if domain == "" {
		t.Skip("set GREGALE_E2E_PREVIEW_DOMAIN to a registered preview domain with its DNS records published")
	}
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxdomain")}
	j.key = tg.scopedKey(t, "sandbox-preview-domain", "sandboxes:write")
	s := newStory(t)
	s.check("domain_is_active", func(t *testing.T) {
		res := tg.run(t, time.Minute, "sandbox", "preview", "domain", "verify", domain, "--json")
		if res.exit != 0 {
			t.Fatalf("verify: exit %d: %s", res.exit, tg.redact(tail(string(res.stderr), 500)))
		}
		if state := object(t, res.stdout)["state"]; state != "active" {
			t.Fatalf("state = %v, want active: %s", state, tail(string(res.stdout), 600))
		}
	})
	s.check("preview_answers_on_the_domain", func(t *testing.T) { j.customDomainPreview(t, domain) })
}

func (j *sandboxJourney) customDomainPreview(t *testing.T, domain string) {
	id := j.createSession(t, map[string]any{"preset": "codex"})
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)
	res := j.data(http.MethodPost, id, token, "/exec", nil, map[string]any{
		"cmd": []string{"node", "-e", `require("http").createServer((q,s)=>s.end("domain-ok")).listen(8080)`}, "background": true,
	})
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("start a server in the guest: %s", j.tg.redact(res.String()))
	}
	port := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/ports", map[string]any{"port": 8080, "visibility": "private"}, j.key)
	j.registerPreviewToken(port.body)
	var pv struct {
		CustomURLs   []string `json:"custom_urls"`
		PreviewToken string   `json:"preview_token"`
	}
	want := "https://8080-" + id + "." + domain
	if port.err != nil || port.status/100 != 2 || json.Unmarshal(port.body, &pv) != nil || !strings.Contains(strings.Join(pv.CustomURLs, " "), want) {
		t.Fatalf("expose port: want %s in custom_urls: %s", want, j.tg.redact(port.String()))
	}
	get := func(url, token string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return resp.StatusCode, string(body)
	}
	eventually(t, "the preview answers on the account's domain", time.Minute, time.Second, func() (bool, string) {
		status, body := get(want, pv.PreviewToken)
		return status == http.StatusOK && body == "domain-ok", strconv.Itoa(status) + " " + tail(body, 200)
	})
	if status, _ := get(want, ""); status != http.StatusNotFound {
		t.Errorf("without its token = %d, want 404", status)
	}
	// TLS completes for a session that does not exist: the certificate is
	// the domain's, not one per sandbox.
	if status, body := get("https://8080-00000000-0000-4000-8000-000000000000."+domain, ""); status == 0 || status == http.StatusOK {
		t.Errorf("a session that does not exist = %d %s, want a refusal over TLS", status, tail(body, 200))
	}
}
