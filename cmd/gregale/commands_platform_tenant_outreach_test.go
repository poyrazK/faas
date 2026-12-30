package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261224150000 — outreach set keeps what its flags leave out, and a
// draft is shown with its text before it is approved.
func TestCmdPlatformTenantOutreach(t *testing.T) {
	current := api.CustomerOutreachTrigger{Trigger: "upgrade", Mode: "auto", Title: "Mine", Body: "My text", Available: true}
	draft := api.CustomerOutreachMessage{ID: "m1", TenantID: "t1", Customer: "Acme", Trigger: "upgrade", Status: "draft", CreatedAt: time.Now()}
	var put *api.CustomerOutreachTriggerRequest
	var calls []string
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		call := r.Method + " " + strings.TrimPrefix(r.URL.String(), "/v1/account/")
		calls = append(calls, call)
		var out any
		switch call {
		case "GET customer-outreach":
			out = api.CustomerOutreachResponse{Triggers: []api.CustomerOutreachTrigger{current}}
		case "PUT customer-outreach/triggers/upgrade":
			put = &api.CustomerOutreachTriggerRequest{}
			_ = json.NewDecoder(r.Body).Decode(put)
			out = current
		case "GET customer-outreach/messages?status=draft":
			out = api.CustomerOutreachMessageList{Messages: []api.CustomerOutreachMessage{draft}, NextBefore: "m1"}
		case "GET customer-outreach/messages/m1":
			out = api.CustomerOutreachMessageDetail{CustomerOutreachMessage: draft, Preview: &api.CustomerOutreachPreview{Title: "Subject", Body: "Hello Acme\na\tb\nlonger word\tc"}}
		case "POST customer-outreach/messages/m1/approve":
			draft.Status = "queued"
			out = draft
		case "PUT platform-tenants/t1/outreach-stop", "DELETE platform-tenants/t1/outreach-stop", "DELETE customer-outreach/keys/shop-auth":
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			t.Errorf("unexpected route %s", call)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	run := func(want int, args ...string) {
		t.Helper()
		if code := main.CmdPlatformTenants(args); code != want {
			t.Fatalf("%v exit %d, want %d", args, code, want)
		}
	}
	file := filepath.Join(t.TempDir(), "body.txt")
	if err := os.WriteFile(file, []byte("New text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		flags []string
		want  api.CustomerOutreachTriggerRequest
	}{
		{[]string{"--mode", "draft"}, api.CustomerOutreachTriggerRequest{Mode: "draft", Title: "Mine", Body: "My text"}},
		{[]string{"--body-file", file}, api.CustomerOutreachTriggerRequest{Mode: "auto", Title: "Mine", Body: "New text"}},
		{[]string{"--default-text"}, api.CustomerOutreachTriggerRequest{Mode: "auto"}},
	} {
		put = nil
		run(0, append([]string{"outreach-set", "--trigger", "upgrade"}, c.flags...)...)
		if put == nil || *put != c.want {
			t.Fatalf("%v sent %+v, want %+v", c.flags, put, c.want)
		}
	}
	run(0, "outreach")
	run(0, "outreach-messages", "--status", "draft")
	run(0, "outreach-message", "--message", "m1")
	run(0, "outreach-approve", "--message", "m1")
	run(0, "outreach-stop", "--id", "t1")
	run(0, "outreach-allow", "--id", "t1")
	run(0, "outreach-disconnect", "--app", "shop-auth")
	for _, want := range []string{"No Auth app is connected", "Next page: --before m1", "Acme", "Hello Acme\na\tb\nlonger word\tc\n", "queued", "Stopped", "Allowed", "Disconnected"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	n := len(calls)
	run(1, "outreach-set", "--trigger", "upgrade")
	run(1, "outreach-set", "--trigger", "upgrade", "--title", "x", "--default-text")
	run(1, "outreach-approve")
	run(1, "outreach-stop", "--id", "t1", "--app", "x")
	if len(calls) != n {
		t.Fatalf("bad usage called %v", calls[n:])
	}
}
