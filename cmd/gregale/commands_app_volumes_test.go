package main_test

// adr: 20261228093500 — a deploy brings the app's volumes to gregale.yaml's,
// and `app volume` lists and refreshes them.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeAppVolumes struct {
	current []api.AppVolume
	readErr error
	puts    [][]api.AppVolumeAttach
}

func (f *fakeAppVolumes) AppVolumes(context.Context, string) (api.AppVolumeList, error) {
	return api.AppVolumeList{Volumes: f.current}, f.readErr
}

func (f *fakeAppVolumes) PutAppVolumes(_ context.Context, _ string, req api.PutAppVolumesRequest) (api.AppVolumeList, error) {
	f.puts = append(f.puts, req.Volumes)
	return api.AppVolumeList{}, nil
}

func TestDeployManifestVolumes(t *testing.T) {
	models := api.AppVolume{VolumeID: "vol-1", Name: "models", MountPath: "/models"}
	unavailable := &api.APIError{Problem: *api.ErrAppVolumesUnavailable()}
	attach := []api.AppVolumeAttach{{Volume: "models", MountPath: "/models"}}
	tests := []struct {
		name, yaml, environment string
		fake                    fakeAppVolumes
		puts                    [][]api.AppVolumeAttach
		wantErr                 bool
	}{
		{name: "adds", yaml: "volumes:\n  - volume: models\n    path: /models\n", puts: [][]api.AppVolumeAttach{attach}},
		{name: "unchanged", yaml: "volumes:\n  - volume: models\n    path: /models\n", fake: fakeAppVolumes{current: []api.AppVolume{models}}},
		{name: "by id", yaml: "volumes:\n  - volume: vol-1\n    path: /models\n", fake: fakeAppVolumes{current: []api.AppVolume{models}}},
		{name: "pins", yaml: "volumes:\n  - volume: models\n    path: /models\n    version: v9\n", fake: fakeAppVolumes{current: []api.AppVolume{models}},
			puts: [][]api.AppVolumeAttach{{{Volume: "models", MountPath: "/models", Version: "v9"}}}},
		{name: "removes", yaml: "volumes: []\n", fake: fakeAppVolumes{current: []api.AppVolume{models}}, puts: [][]api.AppVolumeAttach{{}}},
		{name: "no block leaves them", yaml: "schema_version: 1\n", fake: fakeAppVolumes{current: []api.AppVolume{models}}},
		{name: "another environment", yaml: "volumes:\n  - volume: models\n    path: /models\n", environment: "staging"},
		{name: "off and none wanted", yaml: "volumes: []\n", fake: fakeAppVolumes{readErr: unavailable}},
		{name: "off", yaml: "volumes:\n  - volume: models\n    path: /models\n", fake: fakeAppVolumes{readErr: unavailable}, wantErr: true},
		{name: "in the code", yaml: "volumes:\n  - volume: models\n    path: /app\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(tt.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			err := main.DeployManifestVolumes(t.Context(), &tt.fake, "api", dir, tt.environment)
			if (err != nil) != tt.wantErr || !reflect.DeepEqual(tt.fake.puts, tt.puts) {
				t.Fatalf("puts %+v, err %v", tt.fake.puts, err)
			}
		})
	}
}

func TestAppVolumeCommands(t *testing.T) {
	var refresh api.RefreshAppVolumesRequest
	answer := api.RefreshAppVolumesResponse{UpToDate: true}
	stdout, _ := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/api/volumes":
			_ = json.NewEncoder(w).Encode(api.AppVolumeList{Volumes: []api.AppVolume{
				{Name: "models", MountPath: "/models", LatestVersion: "v2", DeployedVersion: "v1"},
				{Name: "words", MountPath: "/words", Version: "v7", LatestVersion: "v8", DeployedVersion: "v7"}}})
		case "POST /v1/apps/api/volumes/refresh":
			_ = json.NewDecoder(r.Body).Decode(&refresh)
			_ = json.NewEncoder(w).Encode(answer)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	run := func(args ...string) string {
		t.Helper()
		stdout.Reset()
		if code := main.Run(args); code != 0 {
			t.Fatalf("%v = %d: %s", args, code, stdout)
		}
		return stdout.String()
	}
	if out := run("app", "volume", "list", "api"); !strings.Contains(out, "newer data: v2") || !strings.Contains(out, "pinned to v7") {
		t.Fatalf("list: %q", out)
	}
	if out := run("app", "volume", "refresh", "api"); !strings.Contains(out, "already reads the newest") || refresh.Force {
		t.Fatalf("refresh: %q", out)
	}
	answer = api.RefreshAppVolumesResponse{Deployment: &api.DeploymentResponse{ID: "dep-2", Status: "queued"}}
	if out := run("app", "volume", "refresh", "api", "--force", "--no-wait"); !strings.Contains(out, "dep-2") || !refresh.Force {
		t.Fatalf("forced refresh: %q", out)
	}
	wasJSON := *main.JsonOutput
	t.Cleanup(func() { *main.JsonOutput = wasJSON })
	list := []string{"--json", "app", "volume", "list", "api"}
	if out := run(list...); strings.Count(out, "\n") != 2 || !strings.HasPrefix(out, `{`) || !strings.Contains(out, `"models"`) {
		t.Fatalf("list as JSON: %q", out)
	}
	var refreshed api.RefreshAppVolumesResponse
	again := []string{"--json", "app", "volume", "refresh", "api", "--no-wait"}
	if out := run(again...); json.Unmarshal([]byte(out), &refreshed) != nil || refreshed.Deployment == nil || refreshed.Deployment.ID != "dep-2" {
		t.Fatalf("refresh as JSON: %q", out)
	}
}

func TestAppVolumeCommandsJSON(t *testing.T) {
	stdout, _ := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(api.RefreshAppVolumesResponse{UpToDate: true})
			return
		}
		_ = json.NewEncoder(w).Encode(api.AppVolumeList{Volumes: []api.AppVolume{{Name: "models", MountPath: "/models"}, {Name: "words", MountPath: "/words"}}})
	})
	saved := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = saved })

	if code := main.CmdAppVolumes([]string{"list", "api"}); code != 0 {
		t.Fatalf("list = %d", code)
	}
	var names []string
	for line := range strings.Lines(stdout.String()) {
		var v api.AppVolume
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("list line %q: %v", line, err)
		}
		names = append(names, v.Name)
	}
	if !reflect.DeepEqual(names, []string{"models", "words"}) {
		t.Fatalf("listed %v", names)
	}
	stdout.Reset()
	if code := main.CmdAppVolumes([]string{"refresh", "api"}); code != 0 {
		t.Fatalf("refresh = %d", code)
	}
	var out api.RefreshAppVolumesResponse
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || !out.UpToDate {
		t.Fatalf("refresh printed %q: %v", stdout, err)
	}
}
