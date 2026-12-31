package mcpmanagement

import (
	"context"
	"encoding/json"
	"io"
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
	// uploaded is the last volume file written.
	uploaded []byte
	// edited is the last other change to a volume's files.
	edited string
}

func (f *checkpointAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.Path
	if !strings.HasPrefix(r.URL.Path, "/v1/sandbox-") && !strings.HasSuffix(r.URL.Path, "/checkpoints") {
		f.sandboxAPI.serveHTTP(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if key == "PUT /v1/sandbox-volumes/data/files" {
		f.uploaded, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxVolumeUpload{ID: "up-1", Path: r.URL.Query().Get("path"), State: api.SandboxVolumeUploadPending})
		return
	}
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
	case "POST /v1/sandbox-volumes/data/rollback":
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxVolume{ID: "vol-1", Name: "data", CopyFromVersion: "ver-1"})
	case "GET /v1/sandbox-volumes/data/files:list":
		_ = json.NewEncoder(w).Encode(api.SandboxVolumeFileList{Version: "ver-9", Path: r.URL.Query().Get("path"),
			Items: []api.SandboxVolumeFile{{Name: "a", Type: "file"}}})
	case "GET /v1/sandbox-volumes/data/files":
		w.Header().Set(api.SandboxVolumeVersionHeader, "ver-9")
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(map[string]string{"/a": "hello world", "/bin": "\xff\xfe"}[r.URL.Query().Get("path")]))
	case "DELETE /v1/sandbox-volumes/data/files", "POST /v1/sandbox-volumes/data/files:move", "POST /v1/sandbox-volumes/data/files:mkdir":
		f.edited = strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(body))
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxVolumeUpload{ID: "up-1", State: api.SandboxVolumeUploadPending})
	case "GET /v1/sandbox-volumes/data/files:diff":
		_ = json.NewEncoder(w).Encode(api.SandboxVolumeDiff{From: r.URL.Query().Get("from"), To: "ver-9", Path: r.URL.Query().Get("path"),
			Items: []api.SandboxVolumeChange{{Path: "/a", Change: api.SandboxVolumeChangeAdded}}})
	case "GET /v1/sandbox-volumes/data/uploads/up-1":
		_ = json.NewEncoder(w).Encode(api.SandboxVolumeUpload{ID: "up-1", State: api.SandboxVolumeUploadApplied, Version: "ver-10"})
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
	started := callTool(t, ctx, cs, "gregale_start_sandbox_checkpoint", map[string]any{"name": "warm", "session_name": "run", "count": 2}, false)
	if strings.Contains(string(started["sessions"]), testSessionToken) || strings.Count(string(started["sessions"]), "sbx-ready") != 2 {
		t.Fatalf("start = %v", started)
	}
	var start api.StartSandboxCheckpointRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-checkpoints/warm/start"], &start)
	if start.Count != 2 || start.Name != "run" {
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

// adr: 20261228053000
func TestSandboxVolumeFileTools(t *testing.T) {
	f := &checkpointAPI{sandboxAPI: newSandboxAPI(), bodies: map[string]json.RawMessage{}}
	cs, ctx := connectCheckpointClient(t, f)
	out := callTool(t, ctx, cs, "gregale_rollback_sandbox_volume", map[string]any{"name": "data", "version": "ver-1"}, false)
	var req api.RollbackSandboxVolumeRequest
	_ = json.Unmarshal(f.bodies["POST /v1/sandbox-volumes/data/rollback"], &req)
	if req.Version != "ver-1" || string(out["copy_from_version"]) != `"ver-1"` {
		t.Fatalf("rollback = %v, request %+v", out, req)
	}
	if out := callTool(t, ctx, cs, "gregale_list_sandbox_volume_files", map[string]any{"name": "data", "path": "/m"}, false); string(out["path"]) != `"/m"` || string(out["version"]) != `"ver-9"` {
		t.Fatalf("list = %v", out)
	}
	read := func(args map[string]any) map[string]json.RawMessage {
		args["name"] = "data"
		return callTool(t, ctx, cs, "gregale_read_sandbox_volume_file", args, false)
	}
	if out := read(map[string]any{"path": "/a", "offset": 6, "max_bytes": 3}); string(out["content"]) != `"wor"` || string(out["size"]) != "11" ||
		string(out["truncated"]) != "true" || string(out["next_offset"]) != "9" {
		t.Fatalf("part = %v", out)
	}
	if out := read(map[string]any{"path": "/a"}); string(out["content"]) != `"hello world"` || string(out["truncated"]) != "false" {
		t.Fatalf("whole = %v", out)
	}
	if out := read(map[string]any{"path": "/a", "offset": 11}); string(out["bytes"]) != "0" || string(out["truncated"]) != "false" {
		t.Fatalf("at the end = %v", out)
	}
	if out := read(map[string]any{"path": "/bin"}); string(out["encoding"]) != `"base64"` {
		t.Fatalf("binary = %v", out)
	}
	if out := read(map[string]any{"path": "/none"}); string(out["size"]) != "0" {
		t.Fatalf("empty = %v", out)
	}
	out = callTool(t, ctx, cs, "gregale_write_sandbox_volume_file", map[string]any{"name": "data", "path": "/w", "content": "text"}, false)
	if string(f.uploaded) != "text" || string(out["state"]) != `"pending"` || string(out["path"]) != `"/w"` {
		t.Fatalf("write = %v, sent %q", out, f.uploaded)
	}
	if out := callTool(t, ctx, cs, "gregale_get_sandbox_volume_upload", map[string]any{"name": "data", "upload_id": "up-1"}, false); string(out["state"]) != `"applied"` {
		t.Fatalf("upload = %v", out)
	}
	for want, args := range map[string]map[string]any{
		"DELETE /v1/sandbox-volumes/data/files?path=%2Fa&recursive=true":   {"operation": "delete", "path": "/a", "recursive": true},
		`POST /v1/sandbox-volumes/data/files:move {"from":"/a","to":"/b"}`: {"operation": "move", "path": "/a", "to_path": "/b"},
		`POST /v1/sandbox-volumes/data/files:mkdir {"path":"/d"}`:          {"operation": "mkdir", "path": "/d"},
	} {
		args["name"] = "data"
		if out := callTool(t, ctx, cs, "gregale_edit_sandbox_volume_files", args, false); string(out["id"]) != `"up-1"` || !strings.HasPrefix(f.edited, want) {
			t.Errorf("edit = %v, sent %s, want %s", out, f.edited, want)
		}
	}
	if out := callTool(t, ctx, cs, "gregale_diff_sandbox_volume", map[string]any{"name": "data", "from": "ver-1", "path": "/m"}, false); string(out["from"]) != `"ver-1"` || string(out["path"]) != `"/m"` {
		t.Fatalf("diff = %v", out)
	}
	for _, args := range []map[string]any{{"operation": "chmod", "path": "/a"}, {"operation": "delete", "path": "/a", "to_path": "/b"}, {"operation": "move", "path": "/a", "to_path": "/b", "recursive": true}} {
		args["name"] = "data"
		if out := callTool(t, ctx, cs, "gregale_edit_sandbox_volume_files", args, true); toolErrorCode(t, out) != "invalid_argument" {
			t.Errorf("%v = %v", args, out)
		}
	}
	for tool, args := range map[string]map[string]any{
		"gregale_diff_sandbox_volume":       {"name": "data", "from": ""},
		"gregale_rollback_sandbox_volume":   {"name": "data", "version": ""},
		"gregale_read_sandbox_volume_file":  {"name": "data", "path": "/a", "max_bytes": 1 << 20},
		"gregale_write_sandbox_volume_file": {"name": "data", "path": "/w", "content": "a", "content_base64": "YQ=="},
	} {
		if out := callTool(t, ctx, cs, tool, args, true); toolErrorCode(t, out) != "invalid_argument" {
			t.Errorf("%s = %v", tool, out)
		}
	}
}
