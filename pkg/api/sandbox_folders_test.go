package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMountSandboxFolderRequestValidate(t *testing.T) {
	const id = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	for _, tt := range []struct {
		name, id, path, want string
	}{
		{"absolute", id, "/workspace/app/node_modules", "app/node_modules"},
		{"relative", id, "deps/", "deps"},
		{"cleaned", id, "/workspace/a/../b", "b"},
		{"dotted name", id, "..deps", "..deps"},
		{"no snapshot", "", "deps", ""},
		{"not an ID", "latest", "deps", ""},
		{"no path", id, "", ""},
		{"root", id, "/workspace", ""},
		{"root, relative", id, ".", ""},
		{"outside", id, "/etc", ""},
		{"prefix only", id, "/workspace2/x", ""},
		{"climbs", id, "../x", ""},
		{"climbs from inside", id, "/workspace/../etc", ""},
		{"NUL", id, "a\x00b", ""},
		{"long", id, strings.Repeat("a", api.SandboxFolderPathMax+1), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, prob := api.MountSandboxFolderRequest{SnapshotID: tt.id, Path: tt.path}.Validate()
			if got != tt.want || (prob == nil) != (tt.want != "") {
				t.Fatalf("Validate = %q, %v, want %q", got, prob, tt.want)
			}
		})
	}
}
