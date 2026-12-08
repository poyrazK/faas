package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPPatchRequestsBoundedPreview(t *testing.T) {
	const id = "86c45154-b3c1-4a17-93ac-313d45a73076"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sandbox-jobs/"+id+"/patch" ||
			r.URL.Query().Get("preview") != "true" || r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("unexpected patch preview request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxJobPatch{JobID: id, ParentJobID: "original", SourceSnapshotID: "captured",
			SourceSHA256: "digest", ChangedFiles: 2, UnsupportedFiles: 1, Preview: true, PatchTruncated: true,
			Files: []api.SandboxJobPatchFile{{Path: "asset.bin", Change: "modified", Format: "binary"}}})
	}))
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		AllowWrites: true, Toolsets: []string{ToolsetSandbox}, APIBase: backend.URL, Token: testToken,
	}, api.MCPProtocolVersion)
	out := callTool(t, ctx, cs, readSandboxJobPatchTool, map[string]any{"job_id": id}, false)
	var files []api.SandboxJobPatchFile
	if stringField(t, out, "job_id") != id || string(out["preview"]) != "true" || string(out["patch_truncated"]) != "true" ||
		json.Unmarshal(out["files"], &files) != nil || len(files) != 1 || files[0].Format != "binary" {
		t.Fatalf("unexpected preview = %v", out)
	}
}
