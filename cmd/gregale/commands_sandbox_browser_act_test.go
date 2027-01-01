package main_test

// adr: 20261211201414 §7 — `gregale sandbox browser action run` sends a page
// action with its fields, prints the page it left, and refuses bad options
// before any request.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeBrowserActAPI struct {
	mu   sync.Mutex
	reqs []api.SandboxActionRequest
}

func (f *fakeBrowserActAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		const base = "/v1/sandboxes/sbx-1/actions"
		switch {
		case r.Method == http.MethodPost && r.URL.Path == base:
			var req api.SandboxActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxActionAccepted{SandboxID: "sbx-1", Seq: len(f.reqs), Kind: req.Kind, State: "pending"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, base+"/"):
			seq, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, base+"/"))
			code := 0
			kind := f.reqs[seq-1].Kind
			// As the guest answers: more_elements is a bool, and only a
			// wait carries wait_met.
			waitMet := ""
			if kind == "wait" {
				waitMet = `"wait_met":false,`
			}
			_ = json.NewEncoder(w).Encode(api.SandboxActionResult{SandboxID: "sbx-1", Seq: seq, Kind: kind, State: "done",
				ExitCode: &code, Result: json.RawMessage(`{"url":"https://shop.example/cart","title":"Cart",` + waitMet +
					`"elements":[{"ref":1,"role":"checkbox","name":"Gift wrap"},{"ref":2,"role":"button","name":"Pay"}],"more_elements":true,` +
					`"dialogs":[{"type":"confirm","message":"Remove?","answer":"dismissed","by":"policy"}],` +
					`"downloads":[{"state":"completed","bytes":2048,"path":"downloads/receipt.pdf"}]}`)})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func TestSandboxBrowserActionRun(t *testing.T) {
	f := &fakeBrowserActAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	runs := [][]string{
		{"click", "--selector", "#row-3", "--button", "right", "--clicks", "2"},
		{"drag", "--ref", "4", "--to-selector", "#done"},
		{"check", "--selector", "#gift", "--unchecked"},
		{"select", "--ref", "5", "--value", "M", "--value", "L"},
		{"wait", "--wait-for", "network_idle"},
		{"type", "--selector", "input[name=q]", "--text", "", "--submit"},
		{"request_help", "--reason", "payment"},
		{"type_secret", "--ref", "4", "--name", "crm-password", "--submit"},
	}
	for _, args := range runs {
		// A wait whose condition never held exits 1; the rest exit 0.
		want := 0
		if args[0] == "wait" {
			want = 1
		}
		if code := main.Run(append([]string{"sandbox-browser", "act", "sbx-1"}, args...)); code != want {
			restore()
			t.Fatalf("%v = %d, want %d:\n%s", args, code, want, stdout)
		}
	}
	restore()
	if len(f.reqs) != len(runs) {
		t.Fatalf("sent %d actions", len(f.reqs))
	}
	click, drag, check, sel, wait, typed := f.reqs[0], f.reqs[1], f.reqs[2], f.reqs[3], f.reqs[4], f.reqs[5]
	if click.Kind != "click" || click.Selector != "#row-3" || click.Button != "right" || click.ClickCount != 2 || click.Ref != 0 {
		t.Errorf("click sent %+v", click)
	}
	if drag.Ref != 4 || drag.ToSelector != "#done" {
		t.Errorf("drag sent %+v", drag)
	}
	if check.Checked == nil || *check.Checked {
		t.Errorf("check sent %+v", check)
	}
	if strings.Join(sel.Values, ",") != "M,L" {
		t.Errorf("select sent %+v", sel)
	}
	if wait.WaitFor != "network_idle" {
		t.Errorf("wait sent %+v", wait)
	}
	if typed.Text == nil || *typed.Text != "" || !typed.Submit {
		t.Errorf("type sent %+v", typed)
	}
	if help := f.reqs[6]; help.Reason != "payment" || help.Text != nil {
		t.Errorf("request_help sent %+v", help)
	}
	if secret := f.reqs[7]; secret.Name != "crm-password" || secret.Ref != 4 || !secret.Submit || secret.Text != nil {
		t.Errorf("type_secret sent %+v", secret)
	}
	out := stdout.String()
	for _, want := range []string{"Asked for help with entering payment details", "browser watch sbx-1 --control", "https://shop.example/cart Cart", "[1] checkbox Gift wrap", "more elements; name one with --selector",
		"without its condition", `Dialog: confirm "Remove?" dismissed by policy`, "Download: /workspace/downloads/receipt.pdf completed (2048 bytes)"} {
		if !strings.Contains(out, want) {
			t.Errorf("printed no %q:\n%s", want, out)
		}
	}

	// Bad options are refused before any request.
	for _, args := range [][]string{
		{"click", "--ref", "2", "--selector", "#buy"},
		{"hover", "--ref", "2", "--button", "right"},
		{"check", "--ref", "1"},
		{"request_help"},
		{"request_help", "--reason", "bored"},
		{"snapshot", "--reason", "payment"},
		{"type_secret", "--ref", "4"},
		{"type_secret", "--name", "crm-password"},
		{"type_secret", "--ref", "4", "--name", "crm", "--text", "hunter2"},
		{"click", "--ref", "2", "--name", "crm"},
		{"check", "--ref", "1", "--checked", "--unchecked"},
		{"drag", "--ref", "1"},
		{"pdf"},
		{"extract"},
		{"mcp"},
		{"teleport", "--ref", "1"},
		{"click"},
	} {
		if code := main.Run(append([]string{"sandbox-browser", "act", "sbx-1"}, args...)); code == 0 {
			t.Errorf("%v exited 0", args)
		}
	}
	if len(f.reqs) != len(runs) {
		t.Fatalf("refused runs sent %d actions", len(f.reqs)-len(runs))
	}
}
