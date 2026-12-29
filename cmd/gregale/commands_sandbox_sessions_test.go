package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const sessionID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"

// fakeSessionAPI answers the session routes for one persistent session.
type fakeSessionAPI struct {
	mu        sync.Mutex
	state     string
	calls     []string
	listQuery string
	fork      api.ForkSandboxRequest
	created   api.CreateSandboxRequest
	batch     api.CreateSandboxesRequest
	resume    api.ResumeSandboxRequest
	// refuseResume makes a plain resume settle back to paused with the
	// volume-behind refusal as the outcome, as agentd answers one.
	refuseResume bool
	outcome      *api.SandboxOutcome
	pause        api.PauseSandboxRequest
}

func (f *fakeSessionAPI) view() api.Sandbox {
	s := api.Sandbox{ID: sessionID, State: f.state, Kind: "persistent", Preset: "codex", RAMMB: 2048, VolumeGB: 10, Token: "sbx-secret"}
	if f.state == "paused" {
		at := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
		s.PausedAt, s.Durability, s.StoredBytes = &at, "remote", 300<<20
		s.Outcome = f.outcome
	}
	return s
}

func (f *fakeSessionAPI) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		base := "/v1/sandboxes/" + sessionID
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes":
			f.listQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(api.SandboxList{Items: []api.Sandbox{f.view()}})
		case r.Method == http.MethodGet && r.URL.Path == base:
			// A pause or resume settles on the first read after it.
			switch f.state {
			case "pausing":
				f.state = "paused"
			case "resuming":
				f.state = "ready"
				if f.refuseResume && !f.resume.AcceptOlderVolumeVersions {
					f.state = "paused"
					f.outcome = &api.SandboxOutcome{Code: api.CodeSandboxVolumeVersionBehind, Message: api.SandboxVolumeVersionBehindMessage}
				}
			}
			_ = json.NewEncoder(w).Encode(f.view())
		case r.Method == http.MethodPost && r.URL.Path == base+"/pause":
			f.pause = api.PauseSandboxRequest{}
			_ = json.NewDecoder(r.Body).Decode(&f.pause)
			f.state = "pausing"
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(f.view())
		case r.Method == http.MethodPost && r.URL.Path == base+"/resume":
			f.resume = api.ResumeSandboxRequest{}
			_ = json.NewDecoder(r.Body).Decode(&f.resume)
			f.state = "resuming"
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(f.view())
		case r.Method == http.MethodPost && r.URL.Path == base+"/fork":
			_ = json.NewDecoder(r.Body).Decode(&f.fork)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.ForkSandboxResponse{Forks: []api.Sandbox{{ID: "f0f0f0f0-0000-4000-8000-000000000001", State: "queued", Kind: "ephemeral", Token: "sbx-fork"}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			_ = json.NewDecoder(r.Body).Decode(&f.created)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sessionID, State: "queued", Kind: "ephemeral", Token: "sbx-new"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes:batch_create":
			_ = json.NewDecoder(r.Body).Decode(&f.batch)
			out := api.CreateSandboxesResponse{}
			for i := range f.batch.Count {
				out.Sandboxes = append(out.Sandboxes, api.Sandbox{ID: fmt.Sprintf("0b0e6a1c-2f6a-4c8e-9d43-%012d", i+1), State: "queued", Kind: "ephemeral", Token: "sbx-new"})
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && r.URL.Path == base+"/usage":
			at := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
			_ = json.NewEncoder(w).Encode(api.SandboxUsage{SandboxID: sessionID, MeasuredSeconds: 9000, RunningSeconds: 5400,
				PausedSeconds: 3600, FrozenSeconds: 2400, GBHours: 3, PeakMemoryMB: 2100, Final: true, UpdatedAt: &at,
				Estimate: api.SandboxUsageEstimate{AmountMillicents: 15000, RateMillicentsPerGBHour: 5000, Basis: "overage_rate"}})
		case r.Method == http.MethodGet && r.URL.Path == base+"/stats":
			if r.Header.Get("Authorization") != "Bearer sbx-secret" {
				http.Error(w, "token", http.StatusUnauthorized)
				return
			}
			at := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
			cur := api.SandboxStatsSample{At: at, CPUPercent: 37.5, MemoryBytes: 812 << 20, RxBytes: 2048, TxBytes: 1024}
			_ = json.NewEncoder(w).Encode(api.SandboxStats{SandboxID: sessionID, State: "running", VCPUs: 2, MemoryLimitMB: 2048,
				IntervalSeconds: 5, Current: &cur, History: []api.SandboxStatsSample{cur},
				Disk: &api.SandboxDiskUsage{UsedBytes: 700 << 20, TotalBytes: 4 << 30, At: at}})
		case r.Method == http.MethodDelete && r.URL.Path == base:
			f.state = "closed"
			_ = json.NewEncoder(w).Encode(f.view())
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runSessionCLI(t *testing.T, srv *httptest.Server, args ...string) (int, string) {
	t.Helper()
	main.ResetJSONOut(t)
	old := *main.SandboxSessionPoll
	*main.SandboxSessionPoll = time.Millisecond
	t.Cleanup(func() { *main.SandboxSessionPoll = old })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run(args)
	restore()
	return code, out.String()
}

// `gregale sandbox session` pauses and waits, lists paused sessions,
// resumes and waits, forks and closes; it never prints a session token.
func TestSandboxSessionPauseListResumeForkRm(t *testing.T) {
	f := &fakeSessionAPI{state: "ready"}
	srv := f.serve(t)

	code, out := runSessionCLI(t, srv, "sandbox", "session", "pause", sessionID)
	if code != 0 || !strings.Contains(out, "is paused") {
		t.Fatalf("pause = %d %q, want 0 and paused", code, out)
	}
	code, out = runSessionCLI(t, srv, "sandbox", "session", "list", "--paused")
	if code != 0 || f.listQuery != "state=paused" || !strings.Contains(out, sessionID) || !strings.Contains(out, "300.0 MiB") {
		t.Fatalf("list --paused = %d query %q out %q", code, f.listQuery, out)
	}
	code, out = runSessionCLI(t, srv, "sandbox", "session", "get", sessionID)
	if code != 0 || !strings.Contains(out, "durability:  remote") {
		t.Fatalf("get = %d %q", code, out)
	}
	code, out = runSessionCLI(t, srv, "--json", "sandbox", "session", "get", sessionID)
	if code != 0 || strings.Contains(out, "sbx-secret") || !strings.Contains(out, `"stored_bytes"`) {
		t.Fatalf("get --json = %d %q, want no token and stored_bytes", code, out)
	}
	code, out = runSessionCLI(t, srv, "sandbox", "session", "resume", sessionID)
	if code != 0 || !strings.Contains(out, "is ready") {
		t.Fatalf("resume = %d %q, want 0 and ready", code, out)
	}
	code, out = runSessionCLI(t, srv, "sandbox", "session", "fork", sessionID, "--count", "1", "--name", "idea")
	if code != 0 || f.fork.Count != 1 || f.fork.Name != "idea" || !strings.Contains(out, "f0f0f0f0-0000-4000-8000-000000000001") || strings.Contains(out, "sbx-fork") {
		t.Fatalf("fork = %d %q (request %+v)", code, out, f.fork)
	}
	if code, _ = runSessionCLI(t, srv, "sandbox", "session", "fork", sessionID, "--name", "Not_a_name"); code != 1 {
		t.Errorf("fork with a bad name = %d, want 1", code)
	}
	if code, out = runSessionCLI(t, srv, "sandbox", "session", "delete", sessionID); code != 0 || f.state != "closed" {
		t.Fatalf("delete = %d %q, state %s", code, out, f.state)
	}
	if code, _ = runSessionCLI(t, srv, "sandbox", "session", "pause"); code != 1 {
		t.Errorf("pause without an id = %d, want 1", code)
	}
}

// `--no-wait` asks once and does not poll.
func TestSandboxSessionPauseNoWait(t *testing.T) {
	f := &fakeSessionAPI{state: "ready"}
	srv := f.serve(t)
	code, out := runSessionCLI(t, srv, "sandbox", "session", "pause", sessionID, "--no-wait")
	if code != 0 || !strings.Contains(out, "is pausing") || f.pause.Mode != "" {
		t.Fatalf("pause --no-wait = %d %q (mode %q)", code, out, f.pause.Mode)
	}
	if len(f.calls) != 1 {
		t.Errorf("pause --no-wait made %v, want one call", f.calls)
	}
}

// `--mode filesystem` asks to keep the files alone (ADR-20261224185300).
func TestSandboxSessionPauseMode(t *testing.T) {
	f := &fakeSessionAPI{state: "ready"}
	code, out := runSessionCLI(t, f.serve(t), "sandbox", "session", "pause", sessionID, "--mode", "filesystem", "--no-wait")
	if code != 0 || f.pause.Mode != api.SandboxPauseFilesystem {
		t.Fatalf("pause --mode filesystem = %d %q (mode %q)", code, out, f.pause.Mode)
	}
}

// --json prints the session list as NDJSON without session tokens.
func TestSandboxSessionListJSON(t *testing.T) {
	f := &fakeSessionAPI{state: "paused"}
	srv := f.serve(t)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "sandbox-sessions", "list", "--paused"})
	restore()
	var s api.Sandbox
	if code != 0 || json.Unmarshal([]byte(strings.TrimSpace(out.String())), &s) != nil || s.ID != sessionID || s.Token != "" || s.StoredBytes == 0 {
		t.Fatalf("list --json = %d %q", code, out.String())
	}
}

// `gregale sandbox session create` queues one session, or with --count a
// batch in one request; it never prints a session token.
func TestSandboxSessionCreate(t *testing.T) {
	f := &fakeSessionAPI{state: "ready"}
	srv := f.serve(t)
	code, out := runSessionCLI(t, srv, "sandbox", "session", "create", "--label", "eval=run-7", "--cli-app", "example")
	if code != 0 || f.created.Preset != "codex" || f.created.CLIApp != "example" || f.created.Labels["eval"] != "run-7" || !strings.Contains(out, sessionID) || strings.Contains(out, "sbx-new") {
		t.Fatalf("create = %d %q (request %+v)", code, out, f.created)
	}
	code, out = runSessionCLI(t, srv, "--json", "sandbox", "session", "create", "--count", "3", "--template", "evals", "--kind", "ephemeral")
	if code != 0 || f.batch.Count != 3 || f.batch.Template != "evals" || f.batch.Preset != "" || strings.Count(out, `"id"`) != 3 || strings.Contains(out, "sbx-new") {
		t.Fatalf("create --count 3 = %d %q (request %+v)", code, out, f.batch)
	}
	code, _ = runSessionCLI(t, srv, "sandbox", "session", "create", "--private-app", "billing", "--private-app", "billing@staging", "--private-group", "eval-7", "--private-name", "db")
	if p := f.created.Private; code != 0 || p == nil || len(p.Apps) != 2 || p.Apps[1].App != "billing" || p.Apps[1].Environment != "staging" || p.Group != "eval-7" || p.Name != "db" {
		t.Fatalf("create with private access = %d (request %+v)", code, p)
	}
	code, _ = runSessionCLI(t, srv, "sandbox", "session", "create", "--private-caller", "orders@staging")
	if p := f.created.Private; code != 0 || p == nil || len(p.Callers) != 1 || p.Callers[0].App != "orders" || p.Callers[0].Environment != "staging" {
		t.Fatalf("create with a caller = %d (request %+v)", code, p)
	}
	for _, args := range [][]string{
		{"--private-group", "eval-7"},
		{"--private-caller", "orders@sandbox"},
		{"--private-app", "billing@sandbox"},
		{"--private-group", "g", "--private-name", "n", "--count", "2"},
		{"--count", "0"},
		{"--preset", "codex", "--template", "evals"},
		{"--label", "novalue"},
		{"extra"},
	} {
		if code, _ := runSessionCLI(t, srv, append([]string{"sandbox", "session", "create"}, args...)...); code != 1 {
			t.Errorf("create %v = %d, want 1", args, code)
		}
	}
}

// A resume agentd refuses because a named volume's newer copy went with
// its node fails at once with the refusal instead of waiting out the
// timeout, and --accept-older-volume-versions sends the owner's acceptance
// (ADR-20261209094558 amendment 1).
func TestSandboxSessionResumeFromAnOlderVolumeVersion(t *testing.T) {
	f := &fakeSessionAPI{state: "paused", refuseResume: true}
	srv := f.serve(t)
	code, out := runSessionCLI(t, srv, "sandbox", "session", "resume", sessionID, "--wait-timeout", "1m")
	if code == 0 || f.state != "paused" || f.resume.AcceptOlderVolumeVersions {
		t.Fatalf("refused resume = %d %q (request %+v)", code, out, f.resume)
	}
	code, out = runSessionCLI(t, srv, "sandbox", "session", "resume", sessionID, "--accept-older-volume-versions")
	if code != 0 || !strings.Contains(out, "is ready") || !f.resume.AcceptOlderVolumeVersions {
		t.Fatalf("accepting resume = %d %q (request %+v)", code, out, f.resume)
	}
}

// `gregale sandbox session usage` prints the measured use and an estimate
// it labels as not billed.
func TestSandboxSessionUsage(t *testing.T) {
	srv := (&fakeSessionAPI{state: "ready"}).serve(t)
	code, out := runSessionCLI(t, srv, "sandbox", "session", "usage", sessionID)
	for _, want := range []string{"running:   1h30m0s", "idle:      1h0m0s, not billed (40m0s frozen, 20m0s paused)", "3.0000 GB-hours, peak 2100 MB",
		"$0.15 at $0.05/GB-hour, not billed", "final, 2026-12-14T16:00:00Z"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("usage = %d %q, want %q", code, out, want)
		}
	}
	code, out = runSessionCLI(t, srv, "--json", "sandbox", "session", "usage", sessionID)
	var u api.SandboxUsage
	if code != 0 || json.Unmarshal([]byte(out), &u) != nil || u.Estimate.AmountMillicents != 15000 || u.Estimate.Billed {
		t.Fatalf("usage --json = %d %q", code, out)
	}
	if code, _ = runSessionCLI(t, srv, "sandbox", "session", "usage", sessionID, "extra"); code != 1 {
		t.Errorf("usage of two sessions = %d, want 1", code)
	}
}

// `gregale sandbox session stats` reads the data plane with the session
// token; a paused session has none to show.
func TestSandboxSessionStats(t *testing.T) {
	f := &fakeSessionAPI{state: "ready"}
	srv := f.serve(t)
	code, out := runSessionCLI(t, srv, "sandbox", "session", "stats", sessionID)
	for _, want := range []string{"cpu:     37.5% of 2 vCPU", "memory:  812.0 MiB of 2048 MB", "disk:    700.0 MiB of 4.0 GiB used", "received 2.0 KiB, sent 1.0 KiB in 5s"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("stats = %d %q, want %q", code, out, want)
		}
	}
	if strings.Contains(out, "sbx-secret") {
		t.Fatal("stats printed the session token")
	}
	f.state = "paused"
	if code, _ := runSessionCLI(t, srv, "sandbox", "session", "stats", sessionID); code == 0 {
		t.Fatal("stats of a paused session succeeded")
	}
}

// adr: 20261207161113 §12 — --registry-credentials names the project and
// the registries whose stored credentials a Docker session pulls with;
// gregale registry set's https:// form is accepted.
func TestSandboxSessionCreateRegistryCredentials(t *testing.T) {
	f := &fakeSessionAPI{state: "ready"}
	srv := f.serve(t)
	code, out := runSessionCLI(t, srv, "sandbox", "session", "create", "--docker", "--registry-credentials", "shop=ghcr.io,https://Docker.io/")
	rc := f.created.RegistryCredentials
	if code != 0 || !f.created.Docker || rc == nil || rc.Project != "shop" || strings.Join(rc.Registries, " ") != "ghcr.io docker.io" {
		t.Fatalf("create = %d %q (request %+v)", code, out, f.created)
	}
	for _, bad := range []string{"shop", "=ghcr.io", "shop=", "shop=ghcr.io,,quay.io"} {
		if code, _ := runSessionCLI(t, srv, "sandbox", "session", "create", "--docker", "--registry-credentials", bad); code != 1 {
			t.Errorf("--registry-credentials %q = %d", bad, code)
		}
	}
}
