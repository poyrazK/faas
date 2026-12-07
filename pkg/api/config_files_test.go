package api

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidateConfigFiles(t *testing.T) {
	many := make([]ConfigFile, ConfigFilesMax+1)
	for i := range many {
		many[i] = ConfigFile{Target: fmt.Sprintf("/etc/app/f%d", i)}
	}
	big := make([]ConfigFile, ConfigFilesTotalMaxBytes/ConfigFileMaxBytes+1)
	for i := range big {
		big[i] = ConfigFile{Target: fmt.Sprintf("/etc/app/big%d", i), Content: make([]byte, ConfigFileMaxBytes)}
	}
	for _, tc := range []struct {
		name  string
		files []ConfigFile
		want  string
	}{
		{"none", nil, ""},
		{"valid", []ConfigFile{{Target: "/etc/nginx/nginx.conf", Mode: 0o440, Content: []byte("x")}, {Target: "/app/config.json"}}, ""},
		{"relative", []ConfigFile{{Target: "etc/app.conf"}}, "must be an absolute path"},
		{"empty", []ConfigFile{{Target: ""}}, "the target is empty"},
		{"root", []ConfigFile{{Target: "/"}}, "must be a clean path"},
		{"trailing slash", []ConfigFile{{Target: "/etc/app/"}}, "must be a clean path"},
		{"dot dot", []ConfigFile{{Target: "/etc/../app"}}, "must be a clean path"},
		{"newline", []ConfigFile{{Target: "/etc/a\nb"}}, "control character"},
		{"proc", []ConfigFile{{Target: "/proc/self/x"}}, "under /proc"},
		{"tmp", []ConfigFile{{Target: "/tmp"}}, "under /tmp"},
		{"secrets", []ConfigFile{{Target: "/run/secrets/key"}}, "under /run/secrets"},
		{"manifest", []ConfigFile{{Target: "/etc/faas/app.json"}}, "under /etc/faas"},
		{"init", []ConfigFile{{Target: "/sbin/init"}}, "under /sbin/init"},
		{"near a reserved path", []ConfigFile{{Target: "/procfile"}, {Target: "/etc/faasx"}}, ""},
		{"duplicate", []ConfigFile{{Target: "/a"}, {Target: "/a"}}, "declared twice"},
		{"nested", []ConfigFile{{Target: "/a/b/c"}, {Target: "/a"}}, `"/a/b/c" is under config target "/a"`},
		{"mode", []ConfigFile{{Target: "/a", Mode: 0o4755}}, "at most 0777"},
		{"one too large", []ConfigFile{{Target: "/a", Content: make([]byte, ConfigFileMaxBytes+1)}}, "bytes; the limit is"},
		{"too large together", big, "configs total"},
		{"too many", many, "the limit is 32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConfigFiles(tc.files)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestConfigFilesCloneAndEqual(t *testing.T) {
	files := []ConfigFile{{Target: "/a", Content: []byte("x")}}
	clone := CloneConfigFiles(files)
	clone[0].Content[0] = 'y'
	if string(files[0].Content) != "x" {
		t.Fatal("clone shares content")
	}
	if CloneConfigFiles(nil) != nil {
		t.Fatal("nil clone is not nil")
	}
	if !EqualConfigFiles([]ConfigFile{{Target: "/a", Mode: ConfigFileDefaultMode}}, []ConfigFile{{Target: "/a"}}) {
		t.Fatal("the default mode differs from zero")
	}
	if EqualConfigFiles(files, clone) {
		t.Fatal("different content compares equal")
	}
	a, b := ConfigFile{Target: "/a", Content: []byte("1")}, ConfigFile{Target: "/b", Mode: 0o400}
	if !EqualConfigFiles([]ConfigFile{a, b}, []ConfigFile{b, a}) {
		t.Fatal("the same configs in another order differ")
	}
	if ConfigFilesDigest(nil) != "" || ConfigFilesDigest([]ConfigFile{a}) == ConfigFilesDigest([]ConfigFile{b}) {
		t.Fatal("digest does not tell configs apart")
	}
	// A target and content that run together must not collide.
	if ConfigFilesDigest([]ConfigFile{{Target: "/a", Content: []byte("b")}}) == ConfigFilesDigest([]ConfigFile{{Target: "/ab"}}) {
		t.Fatal("digest collides")
	}
	if !ConfigFileTargetReserved("/tmp/x") || ConfigFileTargetReserved("/etc/x") {
		t.Fatal("reserved targets misclassified")
	}
}
