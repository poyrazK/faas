package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20270101160500 — a private port's printed link opens it.
func TestSandboxSessionExpose(t *testing.T) {
	sent := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.ExposeSandboxPortRequest
		if !strings.HasPrefix(r.URL.Path, "/v1/sandboxes/"+sessionID+"/ports") || json.NewDecoder(r.Body).Decode(&req) != nil || req.Port != 3000 {
			http.NotFound(w, r)
			return
		}
		sent = req.Visibility
		token := `,"preview_token":"tok"`
		if sent == api.SandboxPortPublic {
			token = ""
		}
		_, _ = w.Write([]byte(`{"port":3000,"visibility":"` + sent + `","url":"https://p.test"` + token + `}`))
	}))
	defer srv.Close()
	code, out := runSessionCLI(t, srv, "sandbox", "session", "expose", sessionID, "3000")
	if code != 0 || sent != api.SandboxPortPrivate || !strings.Contains(out, "https://p.test/?gregale_preview_token=tok") {
		t.Errorf("private = %d %q (sent %s)", code, out, sent)
	}
	code, out = runSessionCLI(t, srv, "sandbox", "session", "expose", sessionID, "3000", "--public")
	if code != 0 || sent != api.SandboxPortPublic || !strings.Contains(out, "https://p.test") || strings.Contains(out, "token") {
		t.Errorf("public = %d %q (sent %s)", code, out, sent)
	}
	sent = "unsent"
	for _, args := range [][]string{{sessionID}, {sessionID, "http"}, {sessionID, "0"}, {sessionID, "70000"}} {
		if code, _ := runSessionCLI(t, srv, append([]string{"sandbox", "session", "expose"}, args...)...); code == 0 || sent != "unsent" {
			t.Errorf("expose %v = %d, sent %q", args, code, sent)
		}
	}
}
