package main_test

// adr: 20261228093500 §4 — `job volume` reads and replaces a job's volumes.

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestJobVolumeCommands(t *testing.T) {
	var put *api.PutJobVolumesRequest
	stdout, _ := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/jobs/train/volumes":
			_ = json.NewEncoder(w).Encode(api.JobVolumeList{Volumes: []api.JobVolume{
				{Name: "data", MountPath: "/data", Mode: "ro", Version: "v7"}, {Name: "out", MountPath: "/out", Mode: "rw"}}})
		case "GET /v1/jobs/train/runs/run-1/volumes":
			_ = json.NewEncoder(w).Encode(api.JobRunVolumeList{Volumes: []api.JobRunVolume{
				{Name: "data", MountPath: "/data", Mode: "ro", Version: "v7"}, {Name: "out", MountPath: "/out", Mode: "rw", PublishedVersion: "v9"}}})
		case "PUT /v1/jobs/train/volumes":
			put = &api.PutJobVolumesRequest{}
			_ = json.NewDecoder(r.Body).Decode(put)
			out := api.JobVolumeList{}
			for _, v := range put.Volumes {
				out.Volumes = append(out.Volumes, api.JobVolume{Name: v.Volume, MountPath: v.MountPath, Mode: v.Mode, Version: v.Version})
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	run := func(want int, args ...string) string {
		t.Helper()
		stdout.Reset()
		put = nil
		if code := main.Run(append([]string{"job", "volume"}, args...)); code != want {
			t.Fatalf("%v = %d, want %d: %s", args, code, want, stdout)
		}
		return stdout.String()
	}
	if out := run(0, "list", "train"); !strings.Contains(out, "pinned to v7") || !strings.Contains(out, "writes a new version") {
		t.Fatalf("list: %q", out)
	}
	if out := run(0, "list", "train", "--run", "run-1"); !strings.Contains(out, "read v7") || !strings.Contains(out, "wrote v9") {
		t.Fatalf("list a run: %q", out)
	}
	run(0, "set", "train", "data:/data:ro@v7", "words:/words", "out:/out:rw")
	want := []api.JobVolumeAttach{{Volume: "data", MountPath: "/data", Mode: "ro", Version: "v7"},
		{Volume: "words", MountPath: "/words", Mode: "ro"}, {Volume: "out", MountPath: "/out", Mode: "rw"}}
	if put == nil || !reflect.DeepEqual(put.Volumes, want) {
		t.Fatalf("set sent %+v", put)
	}
	if run(0, "set", "train", "--none"); put == nil || put.Volumes == nil || len(put.Volumes) != 0 {
		t.Fatalf("--none sent %+v", put)
	}
	for _, args := range [][]string{{"set", "train"}, {"set", "train", "--none", "a:/a"}, {"set", "train", "a"}, {"set", "train", "a:/a:rw@v1"},
		{"set", "train", "a:/a:rw", "b:/b:rw"}, {"set", "train", "a:/etc/a"}, {"list"}} {
		if run(1, args...); put != nil {
			t.Fatalf("%v was sent", args)
		}
	}
}
