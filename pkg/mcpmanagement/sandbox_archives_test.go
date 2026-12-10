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

func TestSandboxArchiveLinkUsesPublicGatewayAndPrivateSnapshot(t *testing.T) {
	const session = "a87c61e7-3597-4235-97f6-273e80c97e26"
	const snapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	const snapshotPath = "/v1/sandbox-snapshots/" + snapshot
	snap := api.PersistSandboxWorkspaceResponse{SnapshotID: snapshot, Bytes: 123, SHA256: strings.Repeat("ab", 32)}
	link := api.SandboxArchiveLink{SnapshotID: snapshot, Bytes: snap.Bytes, SHA256: snap.SHA256,
		ExpiresAt: time.Now().Add(15 * time.Minute), URL: snapshotPath + "/archive?" + api.SandboxFileLinkTokenParam + "=fixture-ticket"}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandboxes/"+session+"/workspace:persist" ||
			r.Header.Get("Authorization") != "Bearer sandbox-token" {
			t.Errorf("unexpected gateway request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		var req api.PersistSandboxWorkspaceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path != "results/nested" {
			t.Errorf("snapshot request %+v, %v", req, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	}))
	defer gateway.Close()
	var badReceipt, deleted atomic.Bool
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer account-token" {
			t.Error("the control API did not use the account credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+session:
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: session, Token: "sandbox-token", State: "ready"})
		case r.Method == http.MethodPost && r.URL.Path == snapshotPath+"/archive-link":
			result := link
			if badReceipt.Load() {
				result.URL = "https://untrusted.invalid" + link.URL
			}
			_ = json.NewEncoder(w).Encode(result)
		case r.Method == http.MethodDelete && r.URL.Path == snapshotPath:
			deleted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected control request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	m := &management{client: api.NewClient(control.URL, "account-token"), opts: Options{APIBase: control.URL, LogsAPIBase: gateway.URL}}
	args := sandboxArchiveArgs{SandboxID: session, Directory: "/workspace/results/nested"}
	out, err := m.createSandboxArchiveLink(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := out.(api.SandboxArchiveLink)
	if !ok || got.URL != gateway.URL+link.URL || got.Bytes != snap.Bytes || got.SHA256 != snap.SHA256 || deleted.Load() {
		t.Fatalf("tool result %+v, deleted = %v", out, deleted.Load())
	}
	badReceipt.Store(true)
	if _, err := m.createSandboxArchiveLink(t.Context(), args); err == nil || !deleted.Load() {
		t.Fatalf("unexpected link result: %v, deleted = %v", err, deleted.Load())
	}
}
