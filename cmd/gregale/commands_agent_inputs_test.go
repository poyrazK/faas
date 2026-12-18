package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentInputCommands(t *testing.T) {
	const id = "37d2c238-b3d1-4079-9371-638e34720fa2"
	for _, tc := range []struct {
		name   string
		args   []string
		answer string
		want   string
	}{
		{"list", []string{"list"}, "", "Which target?"},
		{"json", []string{"list", "--json"}, "", "input_id"},
		{"choice", []string{"respond", id, "--text", "staging"}, `"staging"`, "Answered"},
		{"form", []string{"respond", "--fields", `{"target":"staging"}`, id, "--json"}, `{"target":"staging"}`, "answered"},
		{"conflict", []string{"respond", id, "--text", "a", "--fields", "{}"}, "", ""},
		{"bad fields", []string{"respond", id, "--fields", `{"target":4}`}, "", ""},
		{"empty", []string{"respond", id, "--text", " "}, "", ""},
		{"bad id", []string{"respond", "bad", "--text", "staging"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if tc.want == "" {
					t.Error("unexpected request")
					http.NotFound(w, r)
					return
				}
				if tc.answer == "" {
					if r.Method != "GET" || r.URL.Path != "/v1/agent-tools/inputs" {
						t.Error(r.Method, r.URL.Path)
					}
					_ = json.NewEncoder(w).Encode(api.AgentInputList{Items: []api.AgentInput{{ID: id, App: "backend", ThreadID: "t", State: "pending",
						AgentQuestion: api.AgentQuestion{Question: "Which target?\x1b[31m", Choices: []string{"staging", "prod"}}}}})
					return
				}
				if r.Method != "POST" || r.URL.Path != "/v1/agent-tools/inputs/"+id+"/answer" {
					t.Error(r.Method, r.URL.Path)
				}
				var body api.AnswerAgentInputRequest
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || string(body.Answer) != tc.answer {
					t.Errorf("answer %s %v", body.Answer, err)
				}
				_ = json.NewEncoder(w).Encode(api.AgentInput{ID: id, State: "answered"})
			}))
			defer srv.Close()
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_test_x")
			t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
			stderr, restoreErr := main.CaptureStderr(t)
			stdout, restoreOut := main.CaptureStdout(t)
			code := main.Run(append([]string{"agent", "input"}, tc.args...))
			restoreOut()
			restoreErr()
			if (tc.want != "") != (code == 0) || !strings.Contains(stdout.String(), tc.want) || strings.Contains(stdout.String(), "\x1b") {
				t.Fatalf("exit %d out %q err %q", code, stdout.String(), stderr.String())
			}
		})
	}
}
