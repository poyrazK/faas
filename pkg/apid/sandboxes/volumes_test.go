package sandboxes_test

// adr: 20261209094558 §2.3 — a create attaches named volumes only with the
// flag on, within SandboxVolumeAttachMax, each at a clean mount path outside
// the system directories, none nesting another; a batch attaches them
// read-only only; the store's writer-lease refusal is a 409 naming the
// writer.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateWithNamedVolumes(t *testing.T) {
	f := newFixture(t)
	var p api.Problem
	body := `{"preset":"codex","volumes":[{"volume":"data","mount_path":"/data"}]}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code < 400 ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("flag off = %d %+v", code, p)
	}
	f.h.Persistent, f.h.NamedVolumes = true, true
	var sb api.Sandbox
	body = `{"preset":"codex","volumes":[{"volume":"data","mount_path":"/data"},{"volume":"weights","mount_path":"/models","mode":"ro","version":"v1"}]}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	got := f.store.admitted.Volumes
	if len(got) != 2 || got[0] != (agentstore.SandboxVolumeAttach{Volume: "data", MountPath: "/data", Mode: "rw"}) ||
		got[1] != (agentstore.SandboxVolumeAttach{Volume: "weights", MountPath: "/models", Mode: "ro", Version: "v1"}) {
		t.Fatalf("admitted volumes = %+v", got)
	}
}

func TestCreateNamedVolumesRefused(t *testing.T) {
	tooMany := make([]string, 0, 5)
	for _, m := range []string{"/a", "/b", "/c", "/d", "/e"} {
		tooMany = append(tooMany, `{"volume":"v`+m[1:]+`","mount_path":"`+m+`","mode":"ro"}`)
	}
	for name, tc := range map[string]struct {
		volumes string
		code    string
	}{
		"over the plan's count": {"[" + strings.Join(tooMany, ",") + "]", api.CodeAgentLimit},
		"relative path":         {`[{"volume":"a","mount_path":"data"}]`, api.CodeValidation},
		"root":                  {`[{"volume":"a","mount_path":"/"}]`, api.CodeValidation},
		"system directory":      {`[{"volume":"a","mount_path":"/usr/local/data"}]`, api.CodeValidation},
		"the workspace":         {`[{"volume":"a","mount_path":"/workspace/data"}]`, api.CodeValidation},
		"unclean path":          {`[{"volume":"a","mount_path":"/data/../etc"}]`, api.CodeValidation},
		"nesting":               {`[{"volume":"a","mount_path":"/data"},{"volume":"b","mount_path":"/data/sub","mode":"ro"}]`, api.CodeValidation},
		"same volume twice":     {`[{"volume":"a","mount_path":"/x","mode":"ro"},{"volume":"a","mount_path":"/y","mode":"ro"}]`, api.CodeValidation},
		"unknown mode":          {`[{"volume":"a","mount_path":"/data","mode":"wo"}]`, api.CodeValidation},
		"writer with a version": {`[{"volume":"a","mount_path":"/data","version":"v1"}]`, api.CodeValidation},
		"no volume":             {`[{"mount_path":"/data"}]`, api.CodeValidation},
		"a long path":           {`[{"volume":"a","mount_path":"/` + strings.Repeat("a", api.SandboxVolumeMountPathMax) + `"}]`, api.CodeValidation},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.h.Persistent, f.h.NamedVolumes = true, true
			var p api.Problem
			body := `{"preset":"codex","volumes":` + tc.volumes + `}`
			if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code < 400 || p.Code != tc.code {
				t.Fatalf("create = %d %+v, want %s", code, p, tc.code)
			}
			if len(f.store.sessions) != 0 {
				t.Fatalf("a refused create admitted %d sessions", len(f.store.sessions))
			}
		})
	}
}

// adr: 20261209094558 §2.5 — a persistent session attaches named volumes,
// but reads only a stored version: its resume mounts what its pause left.
func TestNamedVolumesOnPersistentSessions(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent, f.h.NamedVolumes = true, true
	body := `{"preset":"codex","kind":"persistent","volumes":[{"volume":"data","mount_path":"/data"}]}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", nil); code != http.StatusCreated {
		t.Fatalf("persistent with volumes = %d", code)
	}
	f.store.err = agentstore.ErrNamedVolumeNoVersion
	var p api.Problem
	body = `{"preset":"codex","kind":"persistent","volumes":[{"volume":"data","mount_path":"/data","mode":"ro"}]}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusConflict ||
		p.Code != api.CodeSandboxVolumeVersionNotFound {
		t.Fatalf("persistent reading a volume without a version = %d %+v", code, p)
	}
}

func TestNamedVolumeWriterInUse(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent, f.h.NamedVolumes = true, true
	f.store.err = &agentstore.NamedVolumeInUseError{Volume: "vol-1", Writer: "sb-1"}
	var p api.Problem
	body := `{"preset":"codex","volumes":[{"volume":"data","mount_path":"/data"}]}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusConflict ||
		p.Code != api.CodeSandboxVolumeInUse || !strings.Contains(p.Detail, "sb-1") {
		t.Fatalf("second writer = %d %+v", code, p)
	}
}

func TestBatchCreateWritesNoVolume(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent, f.h.NamedVolumes = true, true
	var p api.Problem
	body := `{"count":2,"preset":"codex","volumes":[{"volume":"data","mount_path":"/data"}]}`
	if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", body, "", &p); code < 400 ||
		p.Code != api.CodeValidation {
		t.Fatalf("batch writer = %d %+v", code, p)
	}
	var got api.CreateSandboxesResponse
	body = `{"count":2,"preset":"codex","volumes":[{"volume":"data","mount_path":"/data","mode":"ro"}]}`
	if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", body, "", &got); code != http.StatusCreated ||
		len(got.Sandboxes) != 2 {
		t.Fatalf("batch readers = %d %+v", code, got)
	}
}

func TestSandboxVolumeMountPath(t *testing.T) {
	for p, ok := range map[string]bool{
		"/data": true, "/home/user/cache": true, "/srv/models": true, "/opt/x": true, "/var/lib/models": false, "/var": false,
		"": false, "data": false, "/": false, "/data/": false, "/a//b": false, "/proc": false, "/etc/x": false,
		"/lib64/x": false, "/tmp": false, "/var/run/x": false, "/a b": false, "/a:b": false, "/" + strings.Repeat("a", 255): false,
	} {
		if got := api.SandboxVolumeMountPathProblem(p) == ""; got != ok {
			t.Errorf("mount path %q ok = %v, want %v", p, got, ok)
		}
	}
	for _, tc := range []struct {
		a, b string
		nest bool
	}{{"/data", "/data", true}, {"/data", "/data/x", true}, {"/data/x", "/data", true}, {"/data", "/database", false}, {"/a", "/b", false}} {
		if got := api.SandboxVolumeMountsNest(tc.a, tc.b); got != tc.nest {
			t.Errorf("nest(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

// attachStore adds a session's named volumes to the fake.
type attachStore struct {
	*fakeStore
	attached []agentstore.SandboxVolumeAttachment
}

func (s *attachStore) SandboxVolumeAttachments(_ context.Context, _ string) ([]agentstore.SandboxVolumeAttachment, error) {
	return s.attached, nil
}

// adr: 20261209094558 §2.3 — GET /v1/sandboxes/{id} lists the session's
// named volumes once the flag is on.
func TestGetListsNamedVolumes(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent, f.h.NamedVolumes = true, true
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex"}`, "", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	f.h.Store = &attachStore{fakeStore: f.store, attached: []agentstore.SandboxVolumeAttachment{
		{VolumeID: "vol-1", Name: "data", Mode: "rw", MountPath: "/data", Position: 2},
		{VolumeID: "vol-2", Name: "weights", Mode: "ro", VersionID: "ver-1", MountPath: "/models", Position: 3},
	}}
	var got api.Sandbox
	if code := f.call(t, f.h.Get, pro(), http.MethodGet, "", "", sb.ID, &got); code != http.StatusOK {
		t.Fatalf("get = %d", code)
	}
	want := []api.SandboxVolumeAttachment{{VolumeID: "vol-1", Name: "data", MountPath: "/data", Mode: "rw"},
		{VolumeID: "vol-2", Name: "weights", MountPath: "/models", Mode: "ro", Version: "ver-1"}}
	if len(got.Volumes) != 2 || got.Volumes[0] != want[0] || got.Volumes[1] != want[1] {
		t.Fatalf("volumes = %+v", got.Volumes)
	}
	f.h.NamedVolumes = false
	if f.call(t, f.h.Get, pro(), http.MethodGet, "", "", sb.ID, &got); len(got.Volumes) != 0 {
		t.Fatalf("flag off volumes = %+v", got.Volumes)
	}
}
