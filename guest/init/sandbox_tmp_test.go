package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestKeepTmpOnImageDisk(t *testing.T) {
	manifest, marker := sandboxManifestRelativePath, api.FullRootfsMarkerPath
	for _, tc := range []struct {
		name   string
		files  []string
		tmp    func(t *testing.T, tmp string)
		onDisk bool
		fails  bool
	}{
		{name: "an image session", files: []string{manifest, marker}, onDisk: true, tmp: func(t *testing.T, tmp string) {
			if err := os.Mkdir(tmp, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tmp, "baked"), []byte("image"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "an image without /tmp", files: []string{manifest, marker}, onDisk: true},
		{name: "a preset session", files: []string{manifest}},
		{name: "a full-rootfs app or job", files: []string{marker}},
		{name: "/tmp is a symlink", files: []string{manifest, marker}, fails: true, tmp: func(t *testing.T, tmp string) {
			if err := os.Symlink("var/tmp", tmp); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range tc.files {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o444); err != nil {
					t.Fatal(err)
				}
			}
			tmp := filepath.Join(root, "tmp")
			if tc.tmp != nil {
				tc.tmp(t, tmp)
			}
			onDisk, err := keepTmpOnImageDisk(root)
			if onDisk != tc.onDisk || (err != nil) != tc.fails {
				t.Fatalf("on disk = %v, err = %v", onDisk, err)
			}
			if !tc.onDisk {
				return
			}
			info, err := os.Stat(tmp)
			if err != nil || info.Mode()&os.ModeSticky == 0 || info.Mode().Perm() != 0o777 {
				t.Fatalf("/tmp mode %v, %v; want sticky 0777", info, err)
			}
			if tc.tmp != nil {
				if got, err := os.ReadFile(filepath.Join(tmp, "baked")); err != nil || string(got) != "image" {
					t.Fatalf("the image's file: %q %v", got, err)
				}
			}
		})
	}
}
