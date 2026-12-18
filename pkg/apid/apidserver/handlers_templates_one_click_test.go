// adr: 20261206162856 — one-click starters deploy from the console.
package apidserver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func newOneClickTemplateServer(t *testing.T, released bool) (http.Handler, *http.Cookie) {
	t.Helper()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(t.Context(), "alice@example.com", "free")
	if err != nil {
		t.Fatalf("seed account: %v", err)
	}
	mgr, err := session.NewEphemeralManager(sessionCookieLifetime)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	cookie := issueDashboardTestCookie(t, store, mgr, acct.ID)
	srv := newServerWithDeps(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, mgr, nil, 15*60_000_000_000, "")
	if released {
		srv.EnablePlatformFlagForAll(platformflags.OneClickStarters)
	}
	return srv.handler(), &http.Cookie{Name: sessionCookie, Value: cookie}
}

func getWithCookie(h http.Handler, cookie *http.Cookie, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	h.ServeHTTP(rec, r)
	return rec
}

func templateDeployHints(t *testing.T, h http.Handler, cookie *http.Cookie) map[string]*templateDeploy {
	t.Helper()
	rec := getWithCookie(h, cookie, "/v1/templates")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/templates = %d: %s", rec.Code, rec.Body)
	}
	var rows []templateView
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode: %v", err)
	}
	hints := map[string]*templateDeploy{}
	for _, row := range rows {
		hints[row.Name] = row.Deploy
	}
	return hints
}

func TestListTemplates_OneClickDeployHints(t *testing.T) {
	h, cookie := newOneClickTemplateServer(t, true)
	hints := templateDeployHints(t, h, cookie)
	if got := hints["hello-node"]; got == nil || *got != (templateDeploy{Type: "app"}) {
		t.Errorf("hello-node deploy = %+v, want an app", got)
	}
	want := templateDeploy{Type: "function", Runtime: "python312", Handler: "handler.handler"}
	if got := hints["function-python"]; got == nil || *got != want {
		t.Errorf("function-python deploy = %+v, want %+v", got, want)
	}
	// ai-chat needs a provider key and slack-bot a signing secret: both keep
	// the CLI step.
	for _, name := range []string{"ai-chat", "slack-bot", "rest-api-postgres"} {
		if hints[name] != nil {
			t.Errorf("%s has a one-click deploy hint %+v", name, hints[name])
		}
	}
}

func TestListTemplates_NoDeployHintsWithoutTheFlag(t *testing.T) {
	h, cookie := newOneClickTemplateServer(t, false)
	for name, hint := range templateDeployHints(t, h, cookie) {
		if hint != nil {
			t.Errorf("%s has a deploy hint with one_click_starters off: %+v", name, hint)
		}
	}
}

// The archive is the CLI's: the bytes `gregale deploy --template` uploads.
func TestTemplateArchive_ServesTheCLIArchive(t *testing.T) {
	h, cookie := newOneClickTemplateServer(t, true)
	rec := getWithCookie(h, cookie, "/v1/templates/hello-node/archive")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Errorf("Content-Type = %q", ct)
	}
	var cli bytes.Buffer
	if err := templates.WriteTarGz("hello-node", &cli); err != nil {
		t.Fatalf("WriteTarGz: %v", err)
	}
	if !bytes.Equal(rec.Body.Bytes(), cli.Bytes()) {
		t.Error("served archive differs from the CLI's")
	}
	files := archiveNames(t, rec.Body.Bytes())
	for _, want := range []string{"hello-node/package.json", "hello-node/handler.js"} {
		if !files[want] {
			t.Errorf("archive lacks %s: %v", want, files)
		}
	}
}

func TestTemplateArchive_NotFound(t *testing.T) {
	on, onCookie := newOneClickTemplateServer(t, true)
	off, offCookie := newOneClickTemplateServer(t, false)
	for _, tc := range []struct {
		name    string
		h       http.Handler
		cookie  *http.Cookie
		starter string
	}{
		{"flag off", off, offCookie, "hello-node"},
		{"needs setup", on, onCookie, "ai-chat"},
		{"unlisted", on, onCookie, "auth"},
		{"unknown", on, onCookie, "nope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := getWithCookie(tc.h, tc.cookie, "/v1/templates/"+tc.starter+"/archive")
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestTemplateArchive_RequiresSession(t *testing.T) {
	h, _ := newOneClickTemplateServer(t, true)
	rec := getWithCookie(h, nil, "/v1/templates/hello-node/archive")
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 401 or 302", rec.Code)
	}
}

func archiveNames(t *testing.T, body []byte) map[string]bool {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	tr := tar.NewReader(gz)
	names := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		names[hdr.Name] = true
	}
}
