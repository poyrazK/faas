package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestParseSandboxSpendLimit(t *testing.T) {
	for value, want := range map[string]int64{"2": 200, "$0.50": 50, "0.01": 1, "1000": 100_000, "0": 0, "-1": 0, "0.001": 0, "1000.01": 0, "two": 0} {
		if got, err := main.ParseSandboxSpendLimit(value); got != want || (err == nil) != (want > 0) {
			t.Errorf("%q = %d, %v", value, got, err)
		}
	}
}

func TestSandboxExecKeepAwakeFlags(t *testing.T) {
	for _, tc := range []struct {
		flags string
		want  string
	}{
		{"--background --keep-awake --spend-limit 2 --quiet-after 5m", ""},
		{"--background --keep-awake --spend-limit 2 --timeout 20h", ""},
		{"--background --keep-awake", "requires --spend-limit"},
		{"--keep-awake --spend-limit 2", "requires --background"},
		{"--background --spend-limit 2", "need --keep-awake"},
		{"--background --timeout 20h", "between 0 and 1h"},
		{"--background --keep-awake --spend-limit 2 --timeout 169h", "between 0 and 168h"},
	} {
		args := append([]string{commandSandboxID}, strings.Fields(tc.flags)...)
		k, _, err := main.ParseSandboxExecKeepAwake(append(args, "--", "npm", "test"))
		if tc.want == "" && (err != nil || k == nil || k.SpendLimitCents != 200) {
			t.Errorf("%s: %+v, %v", tc.flags, k, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", tc.flags, err, tc.want)
		}
	}
}

func TestSandboxKeepAwakePrice(t *testing.T) {
	// 2,048 MB is capped at 2,120 MB and billed 8 MB more: 10.4 cents an hour.
	if got := main.SandboxKeepAwakePrice(2048, 200); !strings.Contains(got, "$0.11 for each hour") || !strings.Contains(got, "$2.00 lasts at least 19h14m") {
		t.Error(got)
	}
}

func TestSandboxHandoffUnattendedTerminal(t *testing.T) {
	record := main.SandboxHandoffRecord{Version: 1, SandboxID: commandSandboxID, Workdir: "/workspace", Conversation: handoffID}
	for _, supported := range []bool{true, false} {
		var starts []*api.SandboxKeepAwake
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Timeout   int64                 `json:"timeout_ms"`
				KeepAwake *api.SandboxKeepAwake `json:"keep_awake"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			starts = append(starts, req.KeepAwake)
			if (req.KeepAwake != nil) != (req.Timeout == 0) {
				t.Errorf("started with %+v", req)
			}
			if req.KeepAwake != nil && !supported {
				api.WriteProblem(w, api.ErrSandboxUnsupported("keep_awake", "not yet"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: commandHandle, TTY: true, Running: true})
		}))
		awake, err := main.StartUnattendedSandboxHandoffTerminal(context.Background(), api.NewClient(server.URL, "account"),
			api.Sandbox{ID: commandSandboxID, Token: "token", State: "ready"}, record, 200)
		server.Close()
		if err != nil || awake != supported || starts[0] == nil || starts[0].SpendLimitCents != 200 || starts[0].QuietMillis != 300_000 {
			t.Fatalf("supported %t: awake %t after %+v: %v", supported, awake, starts, err)
		}
		if !supported && (len(starts) != 2 || starts[1] != nil) {
			t.Fatalf("no attended terminal after the refusal: %+v", starts)
		}
	}
}

// An ephemeral sandbox is deleted soon after Claude stops, with its work.
func TestSandboxHandoffSpendLimitNeedsAPersistentSandbox(t *testing.T) {
	f := newHandoffFixture(t)
	f.persistentLimit = new(int64)
	client := api.NewClient(f.url, "account")
	if _, err := main.CreateSandboxHandoffSession(t.Context(), client, 0, 200); err == nil || !strings.Contains(err.Error(), "needs a persistent sandbox") || len(f.creates) != 1 {
		t.Fatalf("created %+v: %v", f.creates, err)
	}
	starts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			starts++
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: "token", State: "ready", Kind: api.SandboxKindEphemeral})
	}))
	defer server.Close()
	record := main.SandboxHandoffRecord{Version: 1, SandboxID: commandSandboxID, Workdir: "/workspace", Conversation: handoffID}
	if code := main.OpenSandboxHandoff(t.Context(), api.NewClient(server.URL, "account"), record, nil, 200); code == 0 || starts != 0 {
		t.Fatalf("exit %d after %d starts", code, starts)
	}
}

func TestSandboxHandoffSaysALimitStoppedClaude(t *testing.T) {
	stderr := captureStderr(t)
	for _, timedOut := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == commandSandbox {
				_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: "token", State: "ready"})
				return
			}
			exit := 143
			_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: commandHandle, TTY: true, KeepAwake: true, TimedOut: timedOut, ExitCode: &exit}})
		}))
		record := main.SandboxHandoffRecord{Version: 1, SandboxID: commandSandboxID, Workdir: "/workspace", Conversation: handoffID, Terminal: commandHandle}
		found, err := main.RunningSandboxHandoffTerminal(t.Context(), api.NewClient(server.URL, "account"), record)
		server.Close()
		if err != nil || found || strings.Contains(stderr.String(), "stopped there at its spend limit") != timedOut {
			t.Fatalf("timed out %t: found %t, %v, said %q", timedOut, found, err, stderr)
		}
	}
}
