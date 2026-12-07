package rootfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestInjectManifestWritesConfigFiles(t *testing.T) {
	staging := t.TempDir()
	// The image already holds a file at one target: the config replaces it,
	// as Compose's mount hides it.
	if err := os.MkdirAll(filepath.Join(staging, "etc", "nginx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "etc", "nginx", "nginx.conf"), []byte("image default"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := api.AppManifest{Port: 80, ConfigFiles: []api.ConfigFile{
		{Target: "/etc/nginx/nginx.conf", Content: []byte("server {}")},
		{Target: "/srv/app/config/settings.json", Mode: 0o640, Content: []byte(`{"a":1}`)},
	}}
	if err := InjectManifest(staging, m); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, content string
		mode          os.FileMode
	}{
		{"etc/nginx/nginx.conf", "server {}", 0o444},
		{"srv/app/config/settings.json", `{"a":1}`, 0o640},
	} {
		p := filepath.Join(staging, tc.path)
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.content {
			t.Fatalf("%s = %q, want %q", tc.path, got, tc.content)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != tc.mode {
			t.Fatalf("%s mode = %v, want %v", tc.path, info.Mode().Perm(), tc.mode)
		}
	}
}

func TestInjectManifestConfigFileRefusals(t *testing.T) {
	t.Run("a directory in the image", func(t *testing.T) {
		staging := t.TempDir()
		if err := os.MkdirAll(filepath.Join(staging, "etc", "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		err := InjectManifest(staging, api.AppManifest{ConfigFiles: []api.ConfigFile{{Target: "/etc/app"}}})
		if err == nil || !strings.Contains(err.Error(), "is a directory") {
			t.Fatalf("err = %v, want a directory refusal", err)
		}
	})
	t.Run("a link out of the staging tree stays inside it", func(t *testing.T) {
		staging := t.TempDir()
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(staging, "conf")); err != nil {
			t.Fatal(err)
		}
		if err := InjectManifest(staging, api.AppManifest{ConfigFiles: []api.ConfigFile{{Target: "/conf/x", Content: []byte("x")}}}); err != nil {
			t.Logf("refused: %v", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "x")); err == nil {
			t.Fatal("config written outside the staging tree")
		}
	})
	t.Run("a reserved target", func(t *testing.T) {
		err := InjectManifest(t.TempDir(), api.AppManifest{ConfigFiles: []api.ConfigFile{{Target: "/etc/faas/app.json"}}})
		if err == nil || !strings.Contains(err.Error(), "the platform manages") {
			t.Fatalf("err = %v, want a reserved-path refusal", err)
		}
	})
}

func TestRepublishWithManifestRefusesChangedConfigs(t *testing.T) {
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := api.AppManifest{Entrypoint: []string{"/app"}, Port: 80, ConfigFiles: []api.ConfigFile{{Target: "/etc/app.conf", Content: []byte("a")}}}
	next := api.AppManifest{Entrypoint: []string{"/app"}, Port: 81, ConfigFiles: []api.ConfigFile{{Target: "/etc/app.conf", Content: []byte("b")}}}
	src := PublishedLayer{Path: filepath.Join(t.TempDir(), "layer.ext4"), Digest: "sha256:" + strings.Repeat("0", 64), Bytes: 1}
	_, _, err = NewBuilder(wire.ExecRunner{}).RepublishWithManifest(context.Background(), be, "k.ext4", ManifestPatch{Source: src, Old: old, New: next})
	if !errors.Is(err, ErrManifestPatchUnsupported) {
		t.Fatalf("err = %v, want ErrManifestPatchUnsupported", err)
	}
}
