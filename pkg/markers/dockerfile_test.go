package markers

import (
	"path/filepath"
	"testing"
)

func TestDockerfileAtRoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "src.tar.gz")
	writeTarGz(t, path, map[string]string{
		"Dockerfile":                  "FROM root\n",
		"deploy/Dockerfile.prod":      "FROM nested\n",
		"services/api/Dockerfile":     "FROM member\n",
		"services/api/docker/web.dkr": "FROM member-nested\n",
	})
	cases := []struct {
		root, file, want string
	}{
		{"", "", "FROM root\n"},
		{"", "deploy/Dockerfile.prod", "FROM nested\n"},
		{"services/api", "", "FROM member\n"},
		{"services/api", "docker/web.dkr", "FROM member-nested\n"},
		{"", "missing", ""},
	}
	for _, tc := range cases {
		if got := DockerfileAtRoot(path, tc.root, tc.file); got != tc.want {
			t.Fatalf("DockerfileAtRoot(%q, %q) = %q, want %q", tc.root, tc.file, got, tc.want)
		}
	}
}
