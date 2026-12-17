package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Skip hidden rows between visible matches on the same timestamp. The cursor
// resumes from the last returned row, preserving the rest of a tie.
func TestDeploymentPaginationPrivateBoundary(t *testing.T) {
	stamp := time.Date(2026, 12, 16, 12, 34, 56, 123456000, time.UTC)
	firstID := strings.Repeat("f", 32)
	hidden := strings.Repeat("e", 32)
	resume := api.DeploymentCursor(stamp, firstID)
	visible := strings.Repeat("a", 32)
	native := api.DeploymentCursor(stamp, hidden)
	for _, tool := range []string{historyPageTool, "gregale_list_deployments"} {
		t.Run(tool, func(t *testing.T) {
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var page api.DeploymentListResponse
				switch r.URL.Query().Get("before") {
				case "":
					page.Items = []api.DeploymentResponse{{ID: firstID, AppID: "app-one", Scope: "default", Status: "live"}}
					page.NextBefore = stamp.Format(time.RFC3339Nano)
					page.NextCursor = resume
				case resume:
					page.Items = []api.DeploymentResponse{{ID: hidden, AppID: "app-one", Scope: "outside", Status: "failed"}}
					page.NextBefore = stamp.Format(time.RFC3339Nano)
					page.NextCursor = native
				case native:
					page.Items = []api.DeploymentResponse{{ID: visible, AppID: "app-one", Scope: "default", Status: "live"}}
				default:
					t.Error("wrong native boundary")
				}
				_ = json.NewEncoder(w).Encode(page)
			}))
			defer backend.Close()
			opts := catalogOptions(t, backend.URL, []string{ToolsetCore, ToolsetRelease}, true)
			a := workflowAgent(t, backend, opts)
			args := map[string]any{"limit": 1}
			if tool == historyPageTool {
				args["app"] = "alpha"
			}
			first := a.call(tool, args, false)
			raw := string(mustJSON(t, first))
			next := decodeField[string](t, first, "next_before")
			rows := decodeField[[]deploymentView](t, first, "items")
			if !strings.HasPrefix(next, deploymentCursorPrefix) || strings.Contains(raw, hidden) || strings.Contains(raw, native) ||
				strings.Contains(raw, resume) || len(rows) != 1 || rows[0].ID != firstID {
				t.Fatal("boundary disclosed or lost")
			}
			for _, bad := range []string{next + "x", native} {
				args["before"] = bad
				a.call(tool, args, true)
			}
			args["before"] = next
			other := workflowAgent(t, backend, opts)
			other.call(tool, args, true)
			if tool == historyPageTool {
				args["app"] = "beta"
				a.call(tool, args, true)
				args["app"] = "alpha"
			}
			if calls.Load() != 3 {
				t.Fatal("invalid cursor reached the API")
			}
			page := a.call(tool, args, false)
			items := decodeField[[]deploymentView](t, page, "items")
			if len(items) != 1 || items[0].ID != visible || calls.Load() != 5 || decodeField[map[string]any](t, page, "pagination")["has_more"] != false {
				t.Fatal("missing visible tie")
			}
		})
	}
}

func TestDeploymentPaginationRejectsInvalidTuple(t *testing.T) {
	for _, mode := range []string{"repeated", "newer", "larger_id", "wrong_id", "downgrade", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			var reads atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stamp := time.Date(2026, 12, 16, 12, 34, 56, 123456000, time.UTC)
				id := strings.Repeat("b", 32)
				later := reads.Add(1) > 1
				if later {
					switch mode {
					case "newer":
						stamp = stamp.Add(time.Microsecond)
					case "larger_id":
						id = strings.Repeat("c", 32)
					case "wrong_id":
						id = strings.Repeat("a", 32)
					}
				}
				page := api.DeploymentListResponse{Items: []api.DeploymentResponse{{ID: id, AppID: "app-one", Status: "live"}}, NextBefore: stamp.Format(time.RFC3339Nano), NextCursor: api.DeploymentCursor(stamp, id)}
				if later {
					switch mode {
					case "wrong_id":
						page.Items[0].ID = strings.Repeat("c", 32)
					case "downgrade":
						page.NextCursor = ""
					case "malformed":
						page.NextCursor = "d1.invalid"
					}
				}
				_ = json.NewEncoder(w).Encode(page)
			}))
			defer backend.Close()
			a := workflowAgent(t, backend, catalogOptions(t, backend.URL, []string{ToolsetCore}, false))
			args := map[string]any{"app": "alpha", "limit": 1}
			first := a.call(historyPageTool, args, false)
			args["before"] = decodeField[string](t, first, "next_before")
			refused := a.call(historyPageTool, args, true)
			if decodeField[string](t, refused, "code") != "invalid_response" || refused["items"] != nil || reads.Load() != 2 {
				t.Fatal("unsafe continuation accepted")
			}
		})
	}
}

func TestDeploymentPaginationSnapshot(t *testing.T) {
	for _, mode := range []string{"pinned", "legacy", "lost_terminal", "changed_terminal", "malformed", "oversize", "timestamp_only", "maximum"} {
		t.Run(mode, func(t *testing.T) {
			token := "ds1." + strings.Repeat("a", 40)
			switch mode {
			case "legacy":
				token = ""
			case "malformed":
				token = "ds1.%%%"
			case "maximum":
				token = "ds1." + strings.Repeat("a", api.MaxDeploymentSnapshotBytes-4)
			case "oversize":
				token = "ds1." + strings.Repeat("a", api.MaxDeploymentSnapshotBytes)
			}
			var reads atomic.Int32
			first, second := strings.Repeat("b", 32), strings.Repeat("a", 32)
			stamp := time.Date(2026, 12, 16, 12, 34, 56, 0, time.UTC)
			cursor := api.DeploymentCursor(stamp, first)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				page := api.DeploymentListResponse{Snapshot: token}
				if reads.Add(1) == 1 {
					if query.Get("snapshot") != "start" || query.Get("before") != "" {
						t.Error("missing initial snapshot request")
					}
					page.Items = []api.DeploymentResponse{{ID: first, AppID: "app-one", Status: "live"}}
					page.NextCursor = cursor
					page.NextBefore = stamp.Format(time.RFC3339Nano)
					if mode == "timestamp_only" {
						page.NextCursor = ""
					}
				} else {
					if query.Get("snapshot") != token || query.Get("before") != cursor {
						t.Error("changed selection or boundary")
					}
					page.Items = []api.DeploymentResponse{{ID: second, AppID: "app-one", Status: "live"}}
					switch mode {
					case "lost_terminal":
						page.Snapshot = ""
					case "changed_terminal":
						page.Snapshot = "ds1." + strings.Repeat("b", 40)
					}
				}
				_ = json.NewEncoder(w).Encode(page)
			}))
			defer backend.Close()
			a := workflowAgent(t, backend, catalogOptions(t, backend.URL, []string{ToolsetCore}, false))
			args := map[string]any{"app": "alpha", "limit": 1}
			rejectFirst := mode == "malformed" || mode == "oversize" || mode == "timestamp_only"
			start := a.call(historyPageTool, args, rejectFirst)
			if rejectFirst {
				if decodeField[string](t, start, "code") != "invalid_response" || start["items"] != nil {
					t.Fatal("accepted invalid snapshot")
				}
				return
			}
			if decodeField[bool](t, start, "inserts_pinned") != (mode != "legacy") || (token != "" && strings.Contains(string(mustJSON(t, start)), token)) {
				t.Fatal("incorrect snapshot state or leaked native token")
			}
			args["before"] = decodeField[string](t, start, "next_before")
			rejectEnd := mode == "lost_terminal" || mode == "changed_terminal"
			end := a.call(historyPageTool, args, rejectEnd)
			if rejectEnd {
				if decodeField[string](t, end, "code") != "invalid_response" || end["items"] != nil {
					t.Fatal("accepted inconsistent terminal page")
				}
			} else if decodeField[bool](t, end, "inserts_pinned") != (mode != "legacy") || len(decodeField[[]deploymentView](t, end, "items")) != 1 {
				t.Fatal("wrong terminal page")
			}
			if reads.Load() != 2 {
				t.Fatal("unexpected history reads")
			}
		})
	}
}
