package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeCheckpointAPI answers the checkpoint, volume and session-create
// routes, keeping what the CLI sent.
type fakeCheckpointAPI struct {
	mu      sync.Mutex
	calls   []string
	bodies  map[string]json.RawMessage
	polls   int
	vpolls  int
	copying bool
	failure *api.SandboxCheckpointError
}

func (f *fakeCheckpointAPI) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.Method + " " + r.URL.Path
		f.calls = append(f.calls, key)
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		if f.bodies == nil {
			f.bodies = map[string]json.RawMessage{}
		}
		f.bodies[key] = body
		k := api.SandboxCheckpoint{ID: "kp-1", Name: "warm", State: api.SandboxCheckpointSaving}
		vol := api.SandboxVolume{ID: "vol-1", Name: "data", SizeGB: 10}
		switch key {
		case "POST /v1/sandboxes/sbx-1/checkpoints":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(k)
		case "GET /v1/sandbox-checkpoints/warm":
			f.polls++
			if f.polls >= 2 {
				k.State = api.SandboxCheckpointReady
				if f.failure != nil {
					k.State, k.Error = api.SandboxCheckpointFailed, f.failure
				}
			}
			_ = json.NewEncoder(w).Encode(k)
		case "POST /v1/sandbox-checkpoints/warm/start":
			_ = json.NewEncoder(w).Encode(api.StartSandboxCheckpointResponse{Sessions: []api.Sandbox{
				{ID: "sbx-2", State: "starting", Kind: "ephemeral", Token: "secret"},
				{ID: "sbx-3", State: "starting", Kind: "ephemeral", Token: "secret"}}})
		case "DELETE /v1/sandbox-checkpoints/warm", "DELETE /v1/sandbox-volumes/data":
			w.WriteHeader(http.StatusNoContent)
		case "POST /v1/sandbox-volumes":
			var req api.CreateSandboxVolumeRequest
			_ = json.Unmarshal(body, &req)
			if req.FromVersion != "" {
				f.copying, vol.CopyFromVersion = true, req.FromVersion
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(vol)
		case "PATCH /v1/sandbox-volumes/data":
			vol.SizeGB = 20
			_ = json.NewEncoder(w).Encode(vol)
		case "POST /v1/sandbox-volumes/data/versions":
			at := time.Unix(1_800_000_000, 0).UTC()
			vol.WriterSandboxID, vol.VersionRequestedAt = "sbx-1", &at
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(vol)
		case "GET /v1/sandbox-volumes/data":
			f.vpolls++
			switch {
			case f.vpolls < 2 && f.copying:
				vol.CopyFromVersion = "ver-1"
			case f.vpolls < 2:
				at := time.Unix(1_800_000_000, 0).UTC()
				vol.VersionRequestedAt = &at
			default:
				vol.LatestVersion = &api.SandboxVolumeVersion{ID: "ver-9", State: "stored", Reason: "requested"}
			}
			vol.WriterSandboxID = "sbx-1"
			_ = json.NewEncoder(w).Encode(vol)
		case "GET /v1/sandbox-volumes":
			_ = json.NewEncoder(w).Encode(api.SandboxVolumeList{Items: []api.SandboxVolume{vol}})
		case "POST /v1/sandboxes":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: "sbx-9", State: "starting", Kind: "ephemeral"})
		default:
			http.Error(w, "unexpected "+key, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runCheckpointCLI(t *testing.T, srv *httptest.Server, args ...string) (int, string) {
	t.Helper()
	setupCheckpointCLI(t, srv)
	out, restore := main.CaptureStdout(t)
	code := main.Run(args)
	restore()
	return code, out.String()
}

// setupCheckpointCLI points the CLI at srv with fast polls.
func setupCheckpointCLI(t *testing.T, srv *httptest.Server) {
	t.Helper()
	main.ResetJSONOut(t)
	oldVolume := *main.SandboxVolumePoll
	*main.SandboxVolumePoll = time.Millisecond
	t.Cleanup(func() { *main.SandboxVolumePoll = oldVolume })
	old := *main.SandboxCheckpointPoll
	*main.SandboxCheckpointPoll = time.Millisecond
	t.Cleanup(func() { *main.SandboxCheckpointPoll = old })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

// --json prints the checkpoint and volume objects as JSON.
func TestSandboxCheckpointAndVolumeJSON(t *testing.T) {
	f := &fakeCheckpointAPI{}
	srv := f.serve(t)
	for _, args := range [][]string{
		{"sandbox", "checkpoint", "get", "warm", "--json"},
		{"sandbox", "volume", "list", "--json"},
	} {
		setupCheckpointCLI(t, srv)
		out, restore := main.CaptureStdout(t)
		code := main.Run(args)
		restore()
		if code != 0 || !json.Valid([]byte(out.String())) {
			t.Fatalf("%v: code %d, out %q is not JSON", args, code, out.String())
		}
	}
}

// `gregale sandbox checkpoint create` asks for the checkpoint and waits
// until it is ready; a failed checkpoint fails the command.
func TestSandboxCheckpointCreateWaits(t *testing.T) {
	tests := []struct {
		name     string
		failure  *api.SandboxCheckpointError
		wantCode int
	}{
		{name: "ready", wantCode: 0},
		{name: "failed", failure: &api.SandboxCheckpointError{Code: "capture_failed", Message: "vm gone"}, wantCode: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCheckpointAPI{failure: tc.failure}
			code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "checkpoint", "create", "sbx-1", "--name", "warm", "--label", "team=a")
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d; out %q", code, tc.wantCode, out)
			}
			var req api.CreateSandboxCheckpointRequest
			_ = json.Unmarshal(f.bodies["POST /v1/sandboxes/sbx-1/checkpoints"], &req)
			if req.Name != "warm" || req.Labels["team"] != "a" {
				t.Fatalf("request = %+v", req)
			}
			if f.polls < 2 {
				t.Fatalf("polls = %d, want the CLI to wait", f.polls)
			}
			if tc.wantCode == 0 && !strings.Contains(out, "ready") {
				t.Fatalf("out = %q", out)
			}
		})
	}
}

// `start` sends the count and never prints the sessions' tokens.
func TestSandboxCheckpointStart(t *testing.T) {
	f := &fakeCheckpointAPI{}
	code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "checkpoint", "start", "warm", "--count", "2", "--json")
	if code != 0 {
		t.Fatalf("code = %d; out %q", code, out)
	}
	var req api.StartSandboxCheckpointRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-checkpoints/warm/start"], &req)
	if req.Count != 2 {
		t.Fatalf("count = %d", req.Count)
	}
	if !strings.Contains(out, "sbx-2") || !strings.Contains(out, "sbx-3") || strings.Contains(out, "secret") {
		t.Fatalf("out = %q", out)
	}
	if code, _ := runCheckpointCLI(t, f.serve(t), "sandbox", "checkpoint", "rm", "warm"); code != 0 {
		t.Fatalf("rm code = %d", code)
	}
}

func TestSandboxVolumeCommands(t *testing.T) {
	f := &fakeCheckpointAPI{}
	srv := f.serve(t)
	if code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "create", "data", "--size-gb", "10"); code != 0 || !strings.Contains(out, "10 GB") {
		t.Fatalf("create: code %d out %q", code, out)
	}
	var req api.CreateSandboxVolumeRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-volumes"], &req)
	if req.Name != "data" || req.SizeGB != 10 {
		t.Fatalf("create request = %+v", req)
	}
	if code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "resize", "data", "--size-gb", "20"); code != 0 || !strings.Contains(out, "20 GB") {
		t.Fatalf("grow: code %d out %q", code, out)
	}
	if code, out := runCheckpointCLI(t, srv, "sandbox", "volume", "list"); code != 0 || !strings.Contains(out, "data") {
		t.Fatalf("list: code %d out %q", code, out)
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "rm", "data"); code != 0 {
		t.Fatalf("rm: code %d", code)
	}
	if code, _ := runCheckpointCLI(t, srv, "sandbox", "volume", "create", "data"); code == 0 {
		t.Fatal("create without --size-gb succeeded")
	}
}

// `session create --volume` parses NAME:/path[:rw|:ro[@VERSION]] and
// `--checkpoint` names the checkpoint the session starts from.
func TestSandboxSessionCreateVolumesAndCheckpoint(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    []api.SandboxVolumeAttach
		wantKP  string
		wantErr bool
	}{
		{name: "rw default", args: []string{"--volume", "data:/data"},
			want: []api.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: "rw"}}},
		{name: "ro pinned", args: []string{"--volume", "data:/data:ro@ver-1", "--volume", "cache:/cache:ro"},
			want: []api.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: "ro", Version: "ver-1"},
				{Volume: "cache", MountPath: "/cache", Mode: "ro"}}},
		{name: "checkpoint", args: []string{"--checkpoint", "warm"}, wantKP: "warm"},
		{name: "relative path", args: []string{"--volume", "data:data"}, wantErr: true},
		{name: "bad mode", args: []string{"--volume", "data:/data:rx"}, wantErr: true},
		{name: "rw with version", args: []string{"--volume", "data:/data:rw@v"}, wantErr: true},
		{name: "checkpoint with count", args: []string{"--checkpoint", "warm", "--count", "2"}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCheckpointAPI{}
			code, out := runCheckpointCLI(t, f.serve(t), append([]string{"sandbox", "session", "create", "--json"}, tc.args...)...)
			if tc.wantErr {
				if code == 0 || len(f.calls) != 0 {
					t.Fatalf("code = %d calls %v, want a refusal before any request", code, f.calls)
				}
				return
			}
			if code != 0 {
				t.Fatalf("code = %d; out %q", code, out)
			}
			var req api.CreateSandboxRequest
			_ = json.Unmarshal(f.bodies["POST /v1/sandboxes"], &req)
			if req.Checkpoint != tc.wantKP || len(req.Volumes) != len(tc.want) {
				t.Fatalf("request = %+v", req)
			}
			for i := range tc.want {
				if req.Volumes[i] != tc.want[i] {
					t.Fatalf("volume %d = %+v, want %+v", i, req.Volumes[i], tc.want[i])
				}
			}
			if tc.wantKP != "" && req.Preset != "" {
				t.Fatalf("preset = %q, want none with a checkpoint", req.Preset)
			}
		})
	}
}

// adr: 20261209094558 §2.3 — publish asks the writer for a version and
// waits until the volume no longer waits for it.
// adr: 20261209094558 §2.4 — a volume created from a version waits until
// its copy is stored.
func TestSandboxVolumeCreateFromVersionWaits(t *testing.T) {
	f := &fakeCheckpointAPI{}
	code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "volume", "create", "data", "--from-version", "ver-1")
	if code != 0 || !strings.Contains(out, "ver-9") || strings.Contains(out, "copying") {
		t.Fatalf("create: code %d out %q", code, out)
	}
	var req api.CreateSandboxVolumeRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-volumes"], &req)
	if req.FromVersion != "ver-1" || req.SizeGB != 0 || f.vpolls < 2 {
		t.Fatalf("create request = %+v after %d polls", req, f.vpolls)
	}
}

func TestSandboxVolumePublishWaits(t *testing.T) {
	f := &fakeCheckpointAPI{}
	code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "volume", "publish", "data")
	if code != 0 || !strings.Contains(out, "ver-9") {
		t.Fatalf("publish: code %d out %q", code, out)
	}
	if f.vpolls < 2 {
		t.Fatalf("polls = %d, want the CLI to wait", f.vpolls)
	}
}

// adr: 20261227155200 — --snapshot-on-exit asks for it on create, and a
// session's print says how it went.
func TestSandboxSessionSnapshotOnExit(t *testing.T) {
	f := &fakeCheckpointAPI{}
	if code, out := runCheckpointCLI(t, f.serve(t), "sandbox", "session", "create", "--snapshot-on-exit", "--json"); code != 0 {
		t.Fatalf("code = %d; out %q", code, out)
	}
	var req api.CreateSandboxRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandboxes"], &req)
	if !req.SnapshotOnExit {
		t.Fatalf("request = %+v", req)
	}
	for _, tc := range []struct {
		exit *api.SandboxExitSnapshot
		want string
	}{
		{api.NewSandboxExitSnapshot("", "", false), "when the session ends"},
		{api.NewSandboxExitSnapshot("kp-1", "", true), "saved as checkpoint kp-1"},
		{api.NewSandboxExitSnapshot("", api.SandboxExitSnapshotCheckpointLimit, true), "failed: the account is at its plan's checkpoint limit"},
		{nil, ""},
	} {
		out, restore := main.CaptureStdout(t)
		main.PrintSandboxSession(api.Sandbox{ID: "s1", State: "closed", ExitSnapshot: tc.exit})
		restore()
		if got := out.String(); strings.Contains(got, "exit_snapshot") != (tc.want != "") || !strings.Contains(got, tc.want) {
			t.Errorf("print = %q, want %q", got, tc.want)
		}
	}
}
