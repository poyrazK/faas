// adr: 20270101160500 — a session's action on itself reaches apid once, with
// the session's assertion, and nothing but apid's answer comes back.
package outbound

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxSelfService(t *testing.T) {
	var calls int
	var auth, path, body string
	status, answer := http.StatusOK, `{"action":"extend"}`
	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		auth, path, body = r.Header.Get("Authorization"), r.URL.Path, string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer apid.Close()
	s, err := NewSandboxSelfService(apid.URL)
	if err != nil {
		t.Fatal(err)
	}
	session := relayPrincipal{sandbox: &SandboxIdentity{}, assertion: "signed"}
	const ask = `{"action":"extend","extend_s":60}`
	send := func(method, body string, p relayPrincipal) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, api.SandboxSelfPath, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer from-the-guest")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r.WithContext(withRelayPrincipal(r.Context(), p)))
		return w
	}
	if w := send(http.MethodPost, ask, session); w.Code != http.StatusOK || w.Body.String() != answer || calls != 1 ||
		auth != "Bearer signed" || path != api.SandboxSelfActionsPath || body != ask {
		t.Fatalf("answer %d %s; apid got %q %q %q in %d calls", w.Code, w.Body, auth, path, body, calls)
	}
	status, answer = http.StatusForbidden, `{"code":"sandbox_self_service_not_allowed"}`
	if w := send(http.MethodPost, ask, session); w.Code != http.StatusForbidden || w.Body.String() != answer {
		t.Errorf("a refusal = %d %s", w.Code, w.Body)
	}
	for name, a := range map[string]struct {
		status int
		body   string
	}{"apid failed": {http.StatusInternalServerError, `{"secret":"detail"}`}, "a bare 404": {http.StatusNotFound, "404 page not found"}} {
		calls, status, answer = 0, a.status, a.body
		if w := send(http.MethodPost, ask, session); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), a.body) || calls != 1 {
			t.Errorf("%s = %d %s after %d calls", name, w.Code, w.Body, calls)
		}
	}
	calls = 0
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no session":   send(http.MethodPost, ask, relayPrincipal{assertion: "signed"}),
		"no assertion": send(http.MethodPost, ask, relayPrincipal{sandbox: &SandboxIdentity{}}),
		"GET":          send(http.MethodGet, "", session),
		"too large":    send(http.MethodPost, strings.Repeat("x", sandboxSelfRequestMax+1), session),
	} {
		if w.Code < 400 || calls != 0 {
			t.Errorf("%s = %d, %d calls to apid", name, w.Code, calls)
		}
	}
}
