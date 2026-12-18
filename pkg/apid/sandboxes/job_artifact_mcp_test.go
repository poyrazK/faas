package sandboxes_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func assertSandboxJobReportFromMCP(t *testing.T, base, jobID, want string) {
	t.Helper()
	const token = "account-token"
	sdk := api.NewClient(base, token).SetCompletionCache(nil)
	server, err := mcpmanagement.NewServer(sdk, mcpmanagement.Options{
		APIBase: base, Token: token, AllowWrites: true, Toolsets: []string{mcpmanagement.ToolsetSandbox},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	session, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "sandbox-artifact-test"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	list := func(offset int) workspacearchive.FilePage {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{
			Name:      "gregale_list_sandbox_job_artifact_files",
			Arguments: map[string]any{"job_id": jobID, "limit": 1, "offset": offset},
		})
		if err != nil || result.IsError {
			t.Fatalf("list files from closed sandbox: %v, %v", result, err)
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var page workspacearchive.FilePage
		if err := json.Unmarshal(raw, &page); err != nil || len(page.Files) != 1 {
			t.Fatalf("list page at offset %d = %s, %v", offset, raw, err)
		}
		return page
	}
	first := list(0)
	if first.NextOffset != 1 || first.Files[0] != (workspacearchive.FileEntry{Path: "reports/coverage.txt", SizeBytes: int64(len("covered\n"))}) {
		t.Fatalf("first artifact page = %+v", first)
	}
	second := list(first.NextOffset)
	file := second.Files[0]
	if second.NextOffset != 0 || file.Path != "reports/junit.xml" || file.SizeBytes != int64(len(want)) {
		t.Fatalf("second artifact page = %+v", second)
	}

	result, err := client.CallTool(ctx, &mcp.CallToolParams{
		Name:      "gregale_read_sandbox_job_artifact_file",
		Arguments: map[string]any{"job_id": jobID, "path": file.Path},
	})
	if err != nil || result.IsError {
		t.Fatalf("read JUnit from closed sandbox: %v, %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		JobID     string `json:"job_id"`
		Path      string `json:"path"`
		Content   string `json:"content"`
		SizeBytes int    `json:"size_bytes"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &report); err != nil || report.JobID != jobID || report.Path != file.Path ||
		report.Content != want || report.SizeBytes != len(want) || report.Truncated {
		t.Fatalf("read JUnit from closed sandbox: %+v, %v", report, err)
	}
}
