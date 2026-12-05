package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// fanOutServer queues every POST as a task named after its submission order
// and answers GET with status; finished reports exit code 3 for shard 1.
func fanOutServer(t *testing.T, limitAfter int) *[][]string {
	t.Helper()
	var mu sync.Mutex
	var commands [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			if limitAfter > 0 && len(commands) >= limitAfter {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"App task limit reached","status":429,"code":"plan_limit_app_tasks","detail":"hobby plan allows 2 app task(s)","limit":2,"observed":2}`))
				return
			}
			var body struct {
				Command []string `json:"command"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			commands = append(commands, body.Command)
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprint(w, fanOutTask(len(commands)-1, body.Command, "queued", ""))
		case http.MethodGet:
			index := int(r.URL.Path[len(r.URL.Path)-1] - '0')
			exit := `,"exit_code":0`
			status := "succeeded"
			if index == 1 {
				exit, status = `,"exit_code":3`, "failed"
			}
			_, _ = fmt.Fprint(w, fanOutTask(index, commands[index], status, exit))
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return &commands
}

func fanOutTask(index int, command []string, status, extra string) string {
	raw, _ := json.Marshal(command)
	return fmt.Sprintf(`{"id":"00000000-0000-4000-8000-00000000000%d","app_id":"a","deployment_id":"d","kind":"manual","command":%s,"status":%q,"timeout_seconds":30,"max_output_bytes":2048,"stdout_tail":"shard %d\n","created_at":"2026-11-28T00:00:00Z","updated_at":"2026-11-28T00:00:00Z"%s}`, index, raw, status, index, extra)
}

func TestAppExecCountFansOutShardsAndAggregatesExit(t *testing.T) {
	commands := fanOutServer(t, 0)
	out, errOut, restore := main.SwapIO(t)
	defer restore()

	code := main.CmdAppExec("my-app", []string{"--count", "3", "--poll-interval", "1ms", "--", "bin/backfill", "--shard", "{index}/{count}"})
	if code != 3 {
		t.Fatalf("exit = %d, want shard 1's exit code 3; stderr = %s", code, errOut())
	}
	want := [][]string{{"bin/backfill", "--shard", "0/3"}, {"bin/backfill", "--shard", "1/3"}, {"bin/backfill", "--shard", "2/3"}}
	got, _ := json.Marshal(*commands)
	if wantJSON, _ := json.Marshal(want); string(got) != string(wantJSON) {
		t.Fatalf("submitted %s, want %s", got, wantJSON)
	}
	for _, line := range []string{"=== [0]", "shard 0", "=== [2]", "shard 2"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("stdout missing %q:\n%s", line, out.String())
		}
	}
	if !strings.Contains(errOut(), "2 of 3 tasks succeeded") {
		t.Errorf("stderr should summarize: %q", errOut())
	}
}

func TestAppExecCountStopsAtThePlanLimit(t *testing.T) {
	commands := fanOutServer(t, 2)
	_, errOut, restore := main.SwapIO(t)
	defer restore()

	if code := main.CmdAppExec("my-app", []string{"--count", "4", "--detach", "--", "bin/work", "{index}"}); code == 0 {
		t.Fatal("a fan-out refused at the plan limit exited 0")
	}
	if len(*commands) != 2 {
		t.Fatalf("submitted %d, want 2 before the limit", len(*commands))
	}
	for _, want := range []string{"Submitted 2 of 4", "lower --count", "00000000-0000-4000-8000-000000000000", "00000000-0000-4000-8000-000000000001"} {
		if !strings.Contains(errOut(), want) {
			t.Errorf("stderr missing %q:\n%s", want, errOut())
		}
	}
}

func TestAppExecCountRejectsIncompatibleFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--count", "1", "--", "bin/work"},
		{"--count", "101", "--", "bin/work"},
		{"--count", "2", "-it", "--", "sh"},
		{"--count", "2", "--idempotency-key", "k", "--", "bin/work"},
	} {
		_, errOut, restore := main.SwapIO(t)
		if code := main.CmdAppExec("my-app", args); code == 0 || !strings.Contains(errOut(), "--count") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut())
		}
		restore()
	}
}
