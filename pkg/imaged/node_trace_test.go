package imaged

import (
	"archive/tar"
	"bytes"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
	"github.com/onebox-faas/faas/pkg/state"
)

// spec: §4.6
// ADR-20261130205742: a Node app ships only the node_modules files the
// builder's list names, when the list covers the start and release
// commands the deployment runs. A release that calls npx keeps the
// toolchain and still drops the unlisted node_modules files. A list for
// other commands, or none, keeps node_modules as built.
func TestSharedRuntimeAppLayersNodeTrace(t *testing.T) {
	base := minimalConfigBytes()
	digest := digestFor(t, base)
	h := &Handler{
		oci:                   &minimalManifestPuller{manifest: oci.Manifest{Config: oci.Descriptor{Digest: digest}}, layers: map[string][]byte{digest: base}},
		deployBaseRefOverride: "ghcr.io/test/runner-node24@sha256:" + strings.Repeat("4", 64),
		log:                   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	list := func(commands ...string) string {
		q := make([]string, len(commands))
		for i, c := range commands {
			q[i] = `"` + c + `"`
		}
		return `{"version":1,"commands":[` + strings.Join(q, ",") + `],"keep":["node_modules/express/index.js","node_modules/express/package.json","node_modules/@img/sharp-linux-x64/"]}`
	}
	files := map[string]string{
		"app/package.json":                                 `{"scripts":{"start":"node server.js"}}`,
		"app/server.js":                                    "require('express')",
		"app/prisma/migrations/1/migration.sql":            "create table t();",
		"app/node_modules/express/index.js":                "module.exports = 1",
		"app/node_modules/express/package.json":            `{"name":"express"}`,
		"app/node_modules/express/Readme.md":               "docs",
		"app/node_modules/typescript/lib/tsc.js":           "big",
		"app/node_modules/@img/sharp-linux-x64/lib/x.node": "native",
		"app/node_modules/.bin/tsc":                        "link",
		"mise/installs/node/24.1.0/bin/node":               "elf",
		"mise/installs/node/24.1.0/bin/npx":                "npx",
	}
	with := func(l string) map[string]string {
		f := maps.Clone(files)
		f[sharedruntime.NodeTraceList] = l
		return f
	}
	appNames := func(m map[string]string, drop ...string) []string {
		var names []string
		for n := range m {
			if strings.HasPrefix(n, "app/") && !slices.Contains(drop, n) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		return names
	}
	allNames := func(m map[string]string, drop ...string) []string {
		var names []string
		for n := range m {
			if !slices.Contains(drop, n) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		return names
	}
	withBin := func(l string) map[string]string {
		f := with(l)
		f["app/node_modules/.bin/prisma"] = "#!/bin/sh"
		return f
	}
	withShim := func(names []string) []string {
		names = append(names, "usr/", "usr/local/", "usr/local/bin/", sharedruntime.NpxShimPath)
		slices.Sort(names)
		return names
	}
	untraced := []string{"app/node_modules/express/Readme.md", "app/node_modules/typescript/lib/tsc.js", sharedruntime.NodeTraceList}

	tests := []struct {
		name      string
		files     map[string]string
		start     string
		release   string
		toolchain bool
		npxBins   []string
		wantTrace bool
		wantNames []string
	}{
		{
			name: "list covering the start keeps the listed files", files: with(list("node server.js")), start: "node server.js",
			wantTrace: true, wantNames: appNames(with(list("node server.js")), untraced...),
		},
		{
			name: "list covering start and release", files: with(list("node server.js", "node migrate.js")), start: "node server.js", release: "node migrate.js",
			wantTrace: true, wantNames: appNames(with(list("node server.js", "node migrate.js")), untraced...),
		},
		{
			name: "another start keeps node_modules", files: with(list("node server.js")), start: "node server.js --inspect",
			wantNames: appNames(with(list("node server.js"))),
		},
		{
			name: "an untraced release keeps node_modules", files: with(list("node server.js")), start: "node server.js", release: "node migrate.js",
			wantNames: appNames(with(list("node server.js"))),
		},
		{
			name: "no list keeps node_modules", files: files, start: "node server.js",
			wantNames: appNames(files),
		},
		{
			name: "a bad list keeps node_modules", files: with(`{"version":1,"commands":["node server.js"],"keep":["../etc/passwd"]}`), start: "node server.js",
			wantNames: appNames(with(`{"version":1,"commands":["node server.js"],"keep":["../etc/passwd"]}`)),
		},
		{
			name: "npx release keeps the toolchain and the listed files", files: with(list("node server.js", "npx prisma migrate deploy")),
			start: "node server.js", release: "npx prisma migrate deploy", toolchain: true,
			wantTrace: true, wantNames: allNames(with(list("node server.js", "npx prisma migrate deploy")), untraced...),
		},
		{
			name: "npx release without a covering list keeps every layer", files: with(list("node server.js")),
			start: "node server.js", release: "npx prisma migrate deploy", toolchain: true,
			wantNames: allNames(with(list("node server.js"))),
		},
		{
			name: "npx release of an installed bin ships the shim, not the toolchain", files: withBin(list("node server.js", "npx prisma migrate deploy")),
			start: "node server.js", release: "npx prisma migrate deploy", npxBins: []string{"prisma"},
			wantTrace: true, wantNames: withShim(appNames(withBin(list("node server.js", "npx prisma migrate deploy")), untraced...)),
		},
		{
			name: "npx release of a missing bin keeps the toolchain", files: with(list("node server.js", "npx prisma migrate deploy")),
			start: "node server.js", release: "npx prisma migrate deploy", npxBins: []string{"prisma"},
			wantTrace: true, wantNames: allNames(with(list("node server.js", "npx prisma migrate deploy")), untraced...),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := sharedRuntimeArtifactFixture(t, tt.files)
			config, layers, cleanup, err := loadLocalOCIArchiveContext(t.Context(), archive)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			manifest := api.AppManifest{Entrypoint: []string{"/bin/bash", "-c", tt.start}, Env: map[string]string{}}
			_, baseDiffIDs, err := h.runtimeBaseDiffIDs(t.Context(), RuntimeNode24, "")
			if err != nil {
				t.Fatal(err)
			}
			split := sharedRuntimeSplit{keepsToolchain: tt.toolchain, npxBins: tt.npxBins, keepsApp: tt.release != "", releaseCommand: tt.release,
				plan: api.PlanFree, guestInitBytes: 1 << 20}
			got, err := h.sharedRuntimeAppLayersAt(t.Context(), RuntimeNode24, baseDiffIDs, archive, config, layers, &manifest, state.App{Type: state.AppTypeApp}, split)
			if err != nil {
				t.Fatal(err)
			}
			defer got.cleanup()
			if got.NodeTrace != tt.wantTrace {
				t.Fatalf("NodeTrace = %v, want %v (reason %q)", got.NodeTrace, tt.wantTrace, got.Reason)
			}
			if names := layerEntryNames(t, got.layers); !slices.Equal(names, tt.wantNames) {
				t.Fatalf("layer = %q\nwant %q", names, tt.wantNames)
			}
		})
	}
}

// ADR-20261130205742: inside node_modules, symlinks and whiteouts always
// stay; a kept hardlink to a dropped file fails the selection, which then
// keeps node_modules as built.
func TestNodeTraceEntry(t *testing.T) {
	trace := sharedruntime.NodeTrace{Commands: []string{"a"}, Keep: []string{"node_modules/x/index.js"}}
	keep := nodeTraceEntry(trace)
	for _, tt := range []struct {
		hdr  tar.Header
		want bool
	}{
		{tar.Header{Name: "app/node_modules/x/index.js", Typeflag: tar.TypeReg}, true},
		{tar.Header{Name: "app/node_modules/y/index.js", Typeflag: tar.TypeReg}, false},
		{tar.Header{Name: "app/node_modules/y", Typeflag: tar.TypeSymlink, Linkname: ".pnpm/y@1/node_modules/y"}, true},
		{tar.Header{Name: "app/node_modules/.wh.old", Typeflag: tar.TypeReg}, true},
		{tar.Header{Name: "app/node_modules/z/.wh..wh..opq", Typeflag: tar.TypeReg}, true},
		{tar.Header{Name: "app/src/main.js", Typeflag: tar.TypeReg}, true},
		{tar.Header{Name: sharedruntime.NodeTraceList, Typeflag: tar.TypeReg}, false},
	} {
		if got := keep(&tt.hdr); got != tt.want {
			t.Errorf("keep(%s) = %v, want %v", tt.hdr.Name, got, tt.want)
		}
	}

	var layer bytes.Buffer
	tw := tar.NewWriter(&layer)
	for _, hdr := range []tar.Header{
		{Name: "app/node_modules/y/big.js", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "app/node_modules/x/index.js", Typeflag: tar.TypeLink, Linkname: "app/node_modules/y/big.js"},
	} {
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := selectNodeTrace([]io.Reader{bytes.NewReader(gzipBytes(t, layer.Bytes()))}, trace); err == nil {
		t.Fatal("hardlink to a dropped file selected")
	}
}
