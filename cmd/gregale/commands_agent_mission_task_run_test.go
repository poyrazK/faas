package main

// ADR-20261225073835 §7: `task run` against a scripted API.
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const runMission = "a0000000-0000-4000-8000-000000000001"

// missionAPI always has task 1 ready, and answers renewals as if the command
// had settled the task itself once settled is set.
type missionAPI struct {
	mu       sync.Mutex
	claims   int
	actions  []string
	messages int
	settled  bool
}

func (a *missionAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	task := api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 1, Title: "One", State: "claimed", ClaimNumber: 1}}
	if a.settled {
		task.State, task.Claims = "done", []api.AgentMissionTaskClaim{{Number: 1, Outcome: "done"}}
	}
	path := strings.SplitAfter(r.URL.Path, runMission)[1]
	switch {
	case path == "/claims":
		a.claims++
		_ = json.NewEncoder(w).Encode(api.AgentMissionTaskClaimResponse{Claim: &api.AgentMissionTaskHold{Task: task, Token: "mtask_a"}})
	case path == "/tasks/1/messages":
		var page api.AgentMissionTaskMessageList
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		for seq := after + 1; seq <= min(after+100, a.messages); seq++ {
			page.Messages = append(page.Messages, api.AgentMissionTaskMessage{Seq: int64(seq), Kind: "comment", Author: "dana", Body: "note " + strconv.Itoa(seq) + "."})
		}
		if after+100 < a.messages {
			page.NextAfter = int64(after + 100)
		}
		_ = json.NewEncoder(w).Encode(page)
	case path == "/tasks/1":
		_ = json.NewEncoder(w).Encode(task)
	default:
		action := path[strings.LastIndex(path, "/")+1:]
		a.actions = append(a.actions, action)
		if a.settled && action == "renew" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusConflict, Code: api.CodeAgentMissionTaskClaimLost, Title: "Claim lost"})
			return
		}
		_ = json.NewEncoder(w).Encode(task.AgentMissionTask)
	}
}

func newMissionAPI(t *testing.T) (*missionAPI, *api.Client) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &missionAPI{}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	return a, api.NewClient(srv.URL, "test")
}

func TestMissionTaskRunEndsWhenTheCommandCannotStart(t *testing.T) {
	a, client := newMissionAPI(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if code := missionTaskRun(ctx, client, runMission, missionTaskFlags{all: true}, []string{"gregale-no-such-command"}); code == 0 || ctx.Err() != nil {
		t.Fatalf("exit %d, %v", code, ctx.Err())
	}
	if a.claims != 1 || strings.Join(a.actions, " ") != "release" {
		t.Fatalf("%d claims, actions %v", a.claims, a.actions)
	}
}

func TestMissionTaskRunReadsTheNewestMessages(t *testing.T) {
	a, client := newMissionAPI(t)
	a.messages = 250
	got, err := newestMissionMessages(t.Context(), client, runMission, 1)
	if err != nil || len(got) != missionThreadMax || got[0].Seq != 151 || got[len(got)-1].Body != "note 250." {
		t.Fatalf("%d messages, %v", len(got), err)
	}
}

func TestMissionTaskRunStopsAfterTheCommandSettled(t *testing.T) {
	a, client := newMissionAPI(t)
	a.settled = true
	hold := &api.AgentMissionTaskHold{Task: api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 1, ClaimNumber: 1}}, Token: "mtask_a"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct{ lost, err error }
	done := make(chan outcome, 1)
	go func() {
		lost, err := watchMissionTask(ctx, client, runMission, hold, missionTaskFlags{lease: 200 * time.Millisecond}, make(chan error))
		done <- outcome{lost, err}
	}()
	for renewed := false; !renewed; time.Sleep(10 * time.Millisecond) {
		a.mu.Lock()
		renewed = len(a.actions) > 0
		a.mu.Unlock()
	}
	time.Sleep(200 * time.Millisecond) // it now waits for the command
	cancel()
	select {
	case got := <-done:
		if got.lost != nil || got.err != errMissionStopped { //nolint:errorlint // the exact value
			t.Fatalf("%+v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for a command that hangs")
	}
}

func TestMissionClaimTokenOfAnotherWorkerStays(t *testing.T) {
	newMissionAPI(t)
	if err := saveMissionClaim(runMission, 3, missionClaim{Token: "mtask_b"}); err != nil {
		t.Fatal(err)
	}
	dropMissionClaim(runMission, 3, "mtask_a")
	if c, err := loadMissionClaim(runMission, 3); err != nil || c.Token != "mtask_b" {
		t.Fatalf("%+v %v", c, err)
	}
	dropMissionClaim(runMission, 3, "mtask_b")
	if _, err := loadMissionClaim(runMission, 3); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// A plan or result file that is a symlink is refused, so the command cannot
// be led to upload another file.
func TestReadMissionFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	file, link := filepath.Join(dir, "plan.yaml"), filepath.Join(dir, "link.yaml")
	if err := os.WriteFile(file, []byte("tasks: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if raw, err := readMissionFile(file); err != nil || string(raw) != "tasks: []\n" {
		t.Fatalf("regular file: %q %v", raw, err)
	}
	if _, err := readMissionFile(link); err == nil {
		t.Fatal("a symlink was read")
	}
}
