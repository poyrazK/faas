package frameworkprofile

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAnalyzeTarballAtRoot_FlatAndWrappedArchives(t *testing.T) {
	entries := map[string]string{
		"package.json": `{"engines":{"node":"22.11.0"},"dependencies":{"express":"^5"},"scripts":{"start":"node server.js"}}`,
		"server.js":    "app.listen(process.env.PORT);\n",
	}
	for _, tc := range []struct {
		name    string
		entries map[string]string
	}{
		{name: "flat", entries: entries},
		{name: "wrapped", entries: map[string]string{
			"repo/package.json": entries["package.json"],
			"repo/server.js":    entries["server.js"],
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archivePath := writeProfileArchive(t, tc.entries)
			got, err := AnalyzeTarballAtRoot(archivePath, "")
			if err != nil {
				t.Fatal(err)
			}
			if got.Framework != "express" || got.FrameworkVer != "22.11.0" || got.StartCommand != "npm run start" || got.Port != 3000 || !got.Inferred {
				t.Fatalf("profile = %+v, want express/22.11.0/npm run start/3000/inferred", got)
			}
		})
	}
}

func TestAnalyzeTarballAtRoot_UsesSelectedWorkspaceMember(t *testing.T) {
	archivePath := writeProfileArchive(t, map[string]string{
		"package.json":          `{"workspaces":["apps/*"]}`,
		"apps/api/package.json": `{"dependencies":{"hono":"^4"},"scripts":{"start":"node server.js"}}`,
		"apps/api/server.js":    "export default { fetch(){ return new Response('ok') } }\n",
		"apps/web/package.json": `{"dependencies":{"express":"^5"},"scripts":{"start":"node web.js"}}`,
	})
	got, err := AnalyzeTarballAtRoot(archivePath, "apps/api")
	if err != nil {
		t.Fatal(err)
	}
	if got.Framework != "hono" || got.StartCommand != "npm run start" {
		t.Fatalf("profile = %+v, want hono/npm run start", got)
	}
}

func TestAnalyzeTarballAtRoot_BoundsStaticInput(t *testing.T) {
	large := bytes.Repeat([]byte("x"), maxProfileArchiveBytes)
	archivePath := writeProfileArchiveBytes(t, map[string][]byte{
		"package.json": large,
	})
	got, err := AnalyzeTarballAtRoot(archivePath, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Framework != "unknown" || got.Inferred {
		t.Fatalf("profile = %+v, want unknown and not inferred", got)
	}
	seen := false
	for _, warning := range got.Warnings {
		if warning.Code == "profile_input_truncated" {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("warnings = %+v, want profile_input_truncated", got.Warnings)
	}
}

func writeProfileArchive(t *testing.T, entries map[string]string) string {
	contents := make(map[string][]byte, len(entries))
	for name, body := range entries {
		contents[name] = []byte(body)
	}
	return writeProfileArchiveBytes(t, contents)
}

func writeProfileArchiveBytes(t *testing.T, entries map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zr := gzip.NewWriter(f)
	tw := tar.NewWriter(zr)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(tw, bytes.NewReader(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoverFastAPIInTarball(t *testing.T) {
	entries := map[string]string{
		"fixture/README.md":            "Repository fixture",
		"fixture/api/requirements.txt": "fastapi\nuvicorn\n",
		"fixture/api/main.py":          "from fastapi import FastAPI\n\napp = FastAPI()\n",
	}
	root, profile, err := DiscoverFastAPIInTarball(writeProfileArchive(t, entries))
	if err != nil || root != "api" || profile.StartCommand != "uvicorn main:app --host 0.0.0.0 --port $PORT" {
		t.Fatalf("expected the nested FastAPI workload, got %q %+v %v", root, profile, err)
	}
	entries["fixture/worker/requirements.txt"] = entries["fixture/api/requirements.txt"]
	entries["fixture/worker/main.py"] = entries["fixture/api/main.py"]
	if root, _, err := DiscoverFastAPIInTarball(writeProfileArchive(t, entries)); err == nil {
		t.Fatalf("selected %q from two FastAPI workloads", root)
	}
}

// ADR-20261218222848: first Git deploy discovers every inferred HTTP server.
func TestDiscoverWorkloadsInTarball(t *testing.T) {
	entries := map[string]string{
		"fixture/README.md":                       "Repository fixture",
		"fixture/api/requirements.txt":            "fastapi\nuvicorn\n",
		"fixture/api/main.py":                     "from fastapi import FastAPI\n\napp = FastAPI()\n",
		"fixture/web/package.json":                `{"name":"web","scripts":{"start":"node server.js"},"dependencies":{"express":"^4"}}`,
		"fixture/web/server.js":                   "const express = require('express')\n",
		"fixture/web/node_modules/x/package.json": `{"name":"x","scripts":{"start":"node x.js"}}`,
		"fixture/svc/go.mod":                      "module example.com/svc\n\ngo 1.22\n",
		"fixture/svc/main.go":                     "package main\n\nimport \"net/http\"\n\nfunc main() { http.ListenAndServe(\":8080\", nil) }\n",
	}
	archive := writeProfileArchive(t, entries)
	all, err := DiscoverWorkloadsInTarball(archive, IsServerFramework)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range all {
		got = append(got, w.Root+"="+w.Profile.Framework)
	}
	if want := []string{"api=fastapi", "svc=go-net-http", "web=express"}; !slices.Equal(got, want) {
		t.Fatalf("workloads = %v, want %v (node_modules must be skipped)", got, want)
	}
	fastapi, err := DiscoverWorkloadsInTarball(archive, IsFastAPI)
	if err != nil || len(fastapi) != 1 || fastapi[0].Root != "api" {
		t.Fatalf("FastAPI-only discovery = %+v %v", fastapi, err)
	}
}

func TestDiscoverWorkloadsSkipsGuessedEntrypoints(t *testing.T) {
	archive := writeProfileArchive(t, map[string]string{
		"fixture/requirements.txt": "flask\ngunicorn\n",
		"fixture/README.md":        "no application object here",
	})
	workloads, err := DiscoverWorkloadsInTarball(archive, IsServerFramework)
	if err != nil || len(workloads) != 0 {
		t.Fatalf("a guessed Flask entrypoint was discovered: %+v %v", workloads, err)
	}
	profile, err := AnalyzeTarballAtRoot(archive, "")
	if err != nil || profile.Framework != "flask" || ConfidentWorkload(profile, IsServerFramework) {
		t.Fatalf("profile = %+v %v", profile, err)
	}
	if hint := StartCommandHint(profile); !strings.Contains(hint, "hosting.start") || !strings.Contains(hint, "Procfile") {
		t.Fatalf("hint = %q", hint)
	}
	node := Profile{Framework: "express"}
	if hint := StartCommandHint(node); !strings.Contains(hint, "scripts.start") {
		t.Fatalf("node hint = %q", hint)
	}
}

func TestServerFrameworksExcludeUninferredCommands(t *testing.T) {
	for _, framework := range []string{"oci", "unknown", "python", ""} {
		if IsServerFramework(framework) {
			t.Fatalf("%q must not qualify: its start command is not inferred", framework)
		}
	}
}

func TestEveryServerFrameworkHasADisplayName(t *testing.T) {
	for _, framework := range serverFrameworks {
		if name := DisplayName(framework); name == "App" || name == "" {
			t.Errorf("%s has no display name", framework)
		}
	}
	if DisplayName("\x1b[31mevil") != "App" {
		t.Error("unknown framework echoed")
	}
}
