package sandboxes_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

const (
	folderSnapshotID = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	folderArchive    = "folder archive fixture"
)

// folderGuest stands in for the session's data plane.
type folderGuest struct {
	ops      []string
	uploaded string
	stage    string
	renamed  map[string]string
	entries  []sandboxproto.FileInfo
	removed  []string
	refuse   map[string]string // op suffix -> problem code
}

func (g *folderGuest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	g.ops = append(g.ops, op)
	w.Header().Set("Content-Type", "application/json")
	if code := g.refuse[op]; code != "" {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusConflict, Code: code})
		return
	}
	body, _ := io.ReadAll(r.Body)
	switch op {
	case "workspace:hydrate":
		g.uploaded, g.stage = string(body), r.URL.Query().Get("path")
	case "files:list":
		_ = json.NewEncoder(w).Encode(sandboxproto.FileList{Entries: g.entries})
		return
	case "files:remove":
		var req struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(body, &req)
		g.removed = append(g.removed, req.Path)
	case "files:rename":
		g.renamed = map[string]string{}
		_ = json.Unmarshal(body, &g.renamed)
	}
	_, _ = io.WriteString(w, `{}`)
}

func folderFixture(t *testing.T) (*fixture, *folderGuest, string) {
	t.Helper()
	f := newFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	key := agentstore.SandboxSnapshotKey(account, folderSnapshotID)
	if err := files.Put(t.Context(), key, strings.NewReader(folderArchive)); err != nil {
		t.Fatal(err)
	}
	f.store.snapshots = []agentstore.SandboxSnapshot{{ID: folderSnapshotID, AccountID: account, State: agentstore.SandboxSnapshotReady,
		StorageKey: key, Bytes: int64(len(folderArchive)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(folderArchive))),
		ExpiresAt: f.now.Add(time.Hour)}}
	guest := &folderGuest{}
	server := httptest.NewServer(guest)
	t.Cleanup(server.Close)
	f.h.JobClient = api.NewClient(server.URL, "")
	sb, code := f.create(t, pro(), `{"preset":"codex"}`)
	if code != http.StatusCreated {
		t.Fatalf("create returned %d", code)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	return f, guest, sb.ID
}

const mountBody = `{"snapshot_id":"` + folderSnapshotID + `","path":"/workspace/app/node_modules"}`

func TestMountFolderPublishesAVerifiedCopy(t *testing.T) {
	f, guest, id := folderFixture(t)
	var got api.SandboxFolder
	if code := f.call(t, f.h.MountFolder, pro(), http.MethodPost, "", mountBody, id, &got); code != http.StatusCreated {
		t.Fatalf("mount = %d", code)
	}
	want := api.SandboxFolder{SandboxID: id, SnapshotID: folderSnapshotID, Path: "/workspace/app/node_modules", Bytes: int64(len(folderArchive))}
	if got != want {
		t.Errorf("mount answered %+v, want %+v", got, want)
	}
	if ops := strings.Join(guest.ops, " "); ops != "files:list workspace:hydrate files:mkdir files:rename" {
		t.Errorf("guest calls: %s", ops)
	}
	if guest.uploaded != folderArchive || guest.renamed["from"] != guest.stage || guest.renamed["to"] != "app/node_modules" ||
		path.Dir(guest.stage) != "." {
		t.Errorf("uploaded %q to %q, renamed %v", guest.uploaded, guest.stage, guest.renamed)
	}
}

// A mount an apid restart cut short leaves its half-unpacked folder; the next
// mount removes it, and nothing that could belong to a mount still running.
func TestMountFolderClearsAbandonedStages(t *testing.T) {
	f, guest, id := folderFixture(t)
	stage := func(age time.Duration) string {
		return fmt.Sprintf(".gregale-folder-%d-%s", f.now.Add(-age).Unix(), folderSnapshotID)
	}
	for _, name := range []string{stage(time.Hour), stage(time.Minute), ".gregale-folder-mine", "src"} {
		guest.entries = append(guest.entries, sandboxproto.FileInfo{Path: "/workspace/" + name, Type: "dir"})
	}
	if code := f.call(t, f.h.MountFolder, pro(), http.MethodPost, "", mountBody, id, nil); code != http.StatusCreated {
		t.Fatalf("mount = %d", code)
	}
	if !slices.Equal(guest.removed, []string{stage(time.Hour)}) {
		t.Errorf("removed %q, want only the abandoned stage", guest.removed)
	}
}

func TestMountFolderLeavesNothingBehindOnFailure(t *testing.T) {
	t.Run("destination holds files", func(t *testing.T) {
		f, guest, id := folderFixture(t)
		guest.refuse = map[string]string{"files:rename": api.CodeSandboxDirectoryNotEmpty}
		var prob api.Problem
		code := f.call(t, f.h.MountFolder, pro(), http.MethodPost, "", mountBody, id, &prob)
		if code != http.StatusConflict || prob.Code != api.CodeSandboxDirectoryNotEmpty || guest.ops[len(guest.ops)-1] != "files:remove" {
			t.Fatalf("mount = %d %s after %v", code, prob.Code, guest.ops)
		}
	})
	t.Run("archive changed", func(t *testing.T) {
		f, guest, id := folderFixture(t)
		f.store.snapshots[0].SHA256 = strings.Repeat("0", 64)
		code := f.call(t, f.h.MountFolder, pro(), http.MethodPost, "", mountBody, id, nil)
		if code != http.StatusServiceUnavailable || guest.renamed != nil || guest.ops[len(guest.ops)-1] != "files:remove" {
			t.Fatalf("mount = %d after %v", code, guest.ops)
		}
	})
}

func TestMountFolderRefusals(t *testing.T) {
	for _, tt := range []struct {
		name   string
		body   string
		change func(*fixture)
		status int
		code   string
	}{
		{"outside the workspace", `{"snapshot_id":"` + folderSnapshotID + `","path":"/etc"}`, nil, http.StatusBadRequest, api.CodeValidation},
		{"session starting", mountBody, func(f *fixture) { f.store.sessions[0].State = agentstore.SandboxQueued }, http.StatusConflict, api.CodeSandboxNotReady},
		{"snapshot expired", mountBody, func(f *fixture) { f.store.snapshots[0].ExpiresAt = f.now }, http.StatusNotFound, api.CodeSandboxSnapshotNotFound},
		{"snapshot still saving", mountBody, func(f *fixture) { f.store.snapshots[0].State = "pending" }, http.StatusNotFound, api.CodeSandboxSnapshotNotFound},
		{"another account's snapshot", mountBody, func(f *fixture) { f.store.snapshots[0].AccountID = tenant }, http.StatusNotFound, api.CodeSandboxSnapshotNotFound},
		{"protected snapshot", mountBody, func(f *fixture) { f.store.snapshots[0].RequiresAppRead = true }, http.StatusForbidden, ""},
		{"the account's protected snapshot in a tenant's session", mountBody, func(f *fixture) {
			f.store.snapshots[0].RequiresAppRead = true
			f.store.sessions[0].RequiresAppRead, f.store.sessions[0].TenantID = true, tenant
		}, http.StatusForbidden, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, guest, id := folderFixture(t)
			if tt.change != nil {
				tt.change(f)
			}
			var prob api.Problem
			code := f.call(t, f.h.MountFolder, pro(), http.MethodPost, "", tt.body, id, &prob)
			if code != tt.status || tt.code != "" && prob.Code != tt.code || len(guest.ops) != 0 {
				t.Fatalf("mount = %d %s after %v, want %d %s", code, prob.Code, guest.ops, tt.status, tt.code)
			}
		})
	}
}
