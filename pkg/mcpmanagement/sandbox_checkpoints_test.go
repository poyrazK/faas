package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// checkpointAPI answers the checkpoint and volume routes and hands the
// rest to the sandbox fake.
type checkpointAPI struct {
	*sandboxAPI
	bodies map[string]json.RawMessage
}

func (f *checkpointAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.Path
	if !strings.HasPrefix(r.URL.Path, "/v1/sandbox-") && !strings.HasSuffix(r.URL.Path, "/checkpoints") {
		f.sandboxAPI.serveHTTP(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var body json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.bodies[key] = body
	w.Header().Set("Content-Type", "application/json")
	switch key {
	case "POST /v1/sandboxes/sbx-ready/checkpoints":
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxCheckpoint{ID: "kp-1", Name: "warm", State: api.SandboxCheckpointSaving})
	case "POST /v1/sandbox-checkpoints/warm/start":
		_ = json.NewEncoder(w).Encode(api.StartSandboxCheckpointResponse{Sessions: []api.Sandbox{f.session("sbx-ready"), f.session("sbx-ready")}})
	case "DELETE /v1/sandbox-checkpoints/warm", "DELETE /v1/sandbox-volumes/data":
		w.WriteHeader(http.StatusNoContent)
	case "POST /v1/sandbox-volumes":
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(api.SandboxVolume{ID: "vol-1", Name: "data", SizeGB: 10})
	default:
		http.NotFound(w, r)
	}
}

func connectCheckpointClient(t *testing.T, f *checkpointAPI) (*mcp.ClientSession, context.Context) {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(backend.Close)
	s, err := NewServer(api.NewClient(backend.URL, testToken), Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}, APIBase: backend.URL, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "checkpoint-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, ctx
}

// adr: 20261209094558 §1, §2
func TestSandboxCheckpointAndVolumeTools(t *testing.T) {
	f := &checkpointAPI{sandboxAPI: newSandboxAPI(), bodies: map[string]json.RawMessage{}}
	cs, ctx := connectCheckpointClient(t, f)

	created := callTool(t, ctx, cs, "gregale_create_sandbox_checkpoint", map[string]any{"sandbox_id": "sbx-ready", "name": "warm"}, false)
	if !strings.Contains(string(created["checkpoint"]), `"saving"`) || !strings.Contains(string(created["next"]), "gregale_get_sandbox_checkpoint") {
		t.Fatalf("create = %v", created)
	}
	started := callTool(t, ctx, cs, "gregale_start_sandbox_checkpoint", map[string]any{"name": "warm", "count": 2}, false)
	if strings.Contains(string(started["sessions"]), testSessionToken) || strings.Count(string(started["sessions"]), "sbx-ready") != 2 {
		t.Fatalf("start = %v", started)
	}
	var start api.StartSandboxCheckpointRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-checkpoints/warm/start"], &start)
	if start.Count != 2 {
		t.Fatalf("start request = %+v", start)
	}
	callTool(t, ctx, cs, "gregale_delete_sandbox_checkpoint", map[string]any{"name": "warm"}, false)

	callTool(t, ctx, cs, "gregale_create_sandbox_volume", map[string]any{"name": "data", "size_gb": 10}, false)
	var vol api.CreateSandboxVolumeRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-volumes"], &vol)
	if vol.Name != "data" || vol.SizeGB != 10 {
		t.Fatalf("volume request = %+v", vol)
	}
	callTool(t, ctx, cs, "gregale_delete_sandbox_volume", map[string]any{"name": "data"}, false)

	// adr: 20261227155200
	callTool(t, ctx, cs, "gregale_create_sandbox", map[string]any{"checkpoint": "warm", "snapshot_on_exit": true}, false)
	if got := f.created[len(f.created)-1]; got.Checkpoint != "warm" || !got.SnapshotOnExit {
		t.Fatalf("exit snapshot request = %+v", got)
	}
	callTool(t, ctx, cs, "gregale_create_sandbox", map[string]any{"checkpoint": "warm", "volumes": []map[string]any{
		{"volume": "data", "mount_path": "/data"}, {"volume": "cache", "mount_path": "/cache", "mode": "ro", "version": "v1"}}}, false)
	got := f.created[len(f.created)-1]
	want := []api.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: "rw"}, {Volume: "cache", MountPath: "/cache", Mode: "ro", Version: "v1"}}
	if got.Checkpoint != "warm" || got.Preset != "" || len(got.Volumes) != 2 || got.Volumes[0] != want[0] || got.Volumes[1] != want[1] {
		t.Fatalf("create request = %+v", got)
	}
}

func TestSandboxCreateRefusesBadVolumes(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "checkpoint and preset", args: map[string]any{"checkpoint": "warm", "preset": "codex"}},
		{name: "bad mode", args: map[string]any{"preset": "codex", "volumes": []map[string]any{{"volume": "data", "mount_path": "/data", "mode": "rx"}}}},
		{name: "rw version", args: map[string]any{"preset": "codex", "volumes": []map[string]any{{"volume": "data", "mount_path": "/data", "version": "v1"}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &checkpointAPI{sandboxAPI: newSandboxAPI(), bodies: map[string]json.RawMessage{}}
			cs, ctx := connectCheckpointClient(t, f)
			out := callTool(t, ctx, cs, "gregale_create_sandbox", tc.args, true)
			if toolErrorCode(t, out) != "invalid_argument" || len(f.created) != 0 {
				t.Fatalf("out = %v created %v", out, f.created)
			}
		})
	}
}
