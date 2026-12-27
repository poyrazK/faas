package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxSessionFolderSaveAndMount(t *testing.T) {
	const snapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/folders" {
			checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
			var req api.MountSandboxFolderRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != snapshot || req.Path != "/workspace/deps" {
				t.Errorf("mount request %+v, %v", req, err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SandboxFolder{SandboxID: commandSandboxID, SnapshotID: snapshot, Path: "/workspace/deps", Bytes: 5})
			return
		}
		if sandboxCommandRoute(t, w, r, "folder-token") {
			return
		}
		var req api.PersistSandboxWorkspaceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != commandSandbox+"/workspace:persist" || req.Path != "app/node_modules" {
			t.Errorf("save request %s %+v, %v", r.URL.Path, req, err)
		}
		_ = json.NewEncoder(w).Encode(api.PersistSandboxWorkspaceResponse{SnapshotID: snapshot, Bytes: 5})
	})
	if code := main.Run([]string{"sandbox", "session", "folder", "save", commandSandboxID, "/workspace/app/node_modules"}); code != 0 {
		t.Fatalf("save exited %d: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout.String()); got != snapshot {
		t.Fatalf("save printed %q", got)
	}
	if code := main.Run([]string{"sandbox", "session", "folder", "mount", commandSandboxID, snapshot, "--to", "/workspace/deps"}); code != 0 {
		t.Fatalf("mount exited %d: %s", code, stderr)
	}
	if code := main.Run([]string{"sandbox", "session", "folder", "mount", commandSandboxID, snapshot, "--to", "/etc"}); code == 0 {
		t.Fatal("a mount outside the workspace was accepted")
	}
}
