package main_test

// adr: 20261219113705 amendment 1

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseStop(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		reply      string
		status     int
		wantCalls  int
		wantExit   bool
		wantOut    string
		wantStderr string
	}{
		{name: "stops", args: []string{"web", "--env", "staging", "--yes"}, status: http.StatusOK, reply: `{"app":"web","scope":"staging","cancelled":1,"superseded":1}`, wantCalls: 1, wantExit: true, wantOut: "Stopped web's staging scope (1 serving, 1 building)"},
		{name: "nothing", args: []string{"web", "--scope", "staging", "--yes"}, status: http.StatusOK, reply: `{"app":"web","scope":"staging","cancelled":0,"superseded":0}`, wantCalls: 1, wantExit: true, wantOut: "Nothing was serving"},
		{name: "needs-confirmation", args: []string{"web", "--env", "staging"}},
		{name: "needs-scope", args: []string{"web", "--yes"}},
		{name: "refused", args: []string{"web", "--env", "production", "--yes"}, status: http.StatusUnprocessableEntity, reply: `{"title":"Production cannot be stopped","status":422,"code":"app_scope_production","detail":"\"production\" is app web's production scope"}`, wantCalls: 1, wantStderr: "production scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_TOKEN", "test-token")
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/v1/apps/web/environments/") || !strings.HasSuffix(r.URL.Path, "/stop") {
					http.NotFound(w, r)
					return
				}
				calls++
				if tc.status != http.StatusOK {
					w.Header().Set("Content-Type", "application/problem+json")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.reply))
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			var stdout, stderr bytes.Buffer
			prevOut, prevErr := *main.OsStdout, *main.OsStderr
			*main.OsStdout, *main.OsStderr = &stdout, &stderr
			t.Cleanup(func() { *main.OsStdout, *main.OsStderr = prevOut, prevErr })
			code := main.CmdReleaseStop(tc.args)
			if (code == 0) != tc.wantExit {
				t.Fatalf("exit %d, want success %v (stderr %q)", code, tc.wantExit, stderr.String())
			}
			if calls != tc.wantCalls {
				t.Fatalf("API calls = %d, want %d", calls, tc.wantCalls)
			}
			if tc.wantOut != "" && !strings.Contains(stdout.String(), tc.wantOut) {
				t.Fatalf("stdout = %q, want %q", stdout.String(), tc.wantOut)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}

func TestReleaseStopJSON(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "test-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"web","scope":"staging","cancelled":0,"superseded":1}`))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	*main.JsonOutput = true
	var stdout bytes.Buffer
	prevOut := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = prevOut; *main.JsonOutput = false })
	if code := main.CmdReleaseStop([]string{"web", "--env", "staging", "--yes"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var got api.StopAppScopeResponse
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Superseded != 1 || got.Scope != "staging" {
		t.Fatalf("json output = %q (%v)", stdout.String(), err)
	}
}
