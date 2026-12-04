package imaged

import (
	"archive/tar"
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
// ADR-20261129100000: a Nitro app (Nuxt) that starts its server ships only
// .output and package.json when all of /app is over the plan's app layer
// cap, and starts the server on the runner base's Node. An app that fits,
// another start, a release command or a missing server keeps all of /app.
func TestSharedRuntimeAppLayersNitro(t *testing.T) {
	base := minimalConfigBytes()
	digest := digestFor(t, base)
	h := &Handler{
		oci:                   &minimalManifestPuller{manifest: oci.Manifest{Config: oci.Descriptor{Digest: digest}}, layers: map[string][]byte{digest: base}},
		deployBaseRefOverride: "ghcr.io/test/runner-node24@sha256:" + strings.Repeat("4", 64),
		log:                   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	const nuxtPkg = `{"type":"module","scripts":{"build":"nuxt build"},"dependencies":{"nuxt":"^4.2.0"}}`
	nuxt := map[string]string{
		"app/package.json":                          nuxtPkg,
		"app/nuxt.config.ts":                        "export default {}",
		"app/node_modules/nuxt/dist/index.mjs":      "full",
		"app/.output/server/index.mjs":              "server",
		"app/.output/server/node_modules/vue/x.mjs": "bundled",
		"app/.output/public/_nuxt/entry.js":         "client",
		"app/.output/nitro.json":                    `{"preset":"node-server"}`,
		"mise/installs/node/24.1.0/bin/node":        "elf",
	}
	outputNames := []string{"app/.output/nitro.json", "app/.output/public/_nuxt/entry.js", "app/.output/server/index.mjs", "app/.output/server/node_modules/vue/x.mjs", "app/package.json"}
	allNames := append(slices.Clone(outputNames), "app/node_modules/nuxt/dist/index.mjs", "app/nuxt.config.ts")
	slices.Sort(allNames)
	withStartScript := maps.Clone(nuxt)
	withStartScript["app/package.json"] = `{"scripts":{"build":"nuxt build","start":"node .output/server/index.mjs"},"dependencies":{"nuxt":"^4.2.0"}}`
	noServer := maps.Clone(nuxt)
	delete(noServer, "app/.output/server/index.mjs")
	bunPreset := maps.Clone(nuxt)
	bunPreset["app/.output/nitro.json"] = `{"preset":"bun"}`
	noBuildInfo := maps.Clone(nuxt)
	delete(noBuildInfo, "app/.output/nitro.json")
	noBuildInfoNames := slices.DeleteFunc(slices.Clone(allNames), func(n string) bool { return n == "app/.output/nitro.json" })

	tiny := api.Limits{AppLayerMaxMB: 1}
	huge := api.Limits{AppLayerMaxMB: 1 << 20}
	tests := []struct {
		name      string
		files     map[string]string
		start     string
		limits    api.Limits
		release   bool
		wantArgv  []string
		wantNames []string
	}{
		{
			name: "over the cap ships only the output", files: nuxt, start: "node .output/server/index.mjs", limits: tiny,
			wantArgv: sharedruntime.NitroOutputStart, wantNames: outputNames,
		},
		{
			name: "start script over the cap ships only the output", files: withStartScript, start: "npm run start", limits: tiny,
			wantArgv: sharedruntime.NitroOutputStart, wantNames: outputNames,
		},
		{
			name: "fits the cap keeps all of /app", files: nuxt, start: "node .output/server/index.mjs", limits: huge,
			wantArgv: []string{"/bin/sh", "-c", "exec node .output/server/index.mjs"}, wantNames: allNames,
		},
		{
			name: "release command keeps all of /app", files: nuxt, start: "node .output/server/index.mjs", limits: tiny, release: true,
			wantArgv: []string{"/bin/sh", "-c", "exec node .output/server/index.mjs"}, wantNames: allNames,
		},
		{
			name: "another start keeps all of /app", files: nuxt, start: "node .output/server/index.mjs --inspect", limits: tiny,
			wantArgv: []string{"/bin/sh", "-c", "exec node .output/server/index.mjs --inspect"}, wantNames: allNames,
		},
		{
			name: "no server keeps all of /app", files: noServer, start: "node .output/server/index.mjs", limits: tiny,
			wantArgv:  []string{"/bin/sh", "-c", "exec node .output/server/index.mjs"},
			wantNames: []string{"app/.output/nitro.json", "app/.output/public/_nuxt/entry.js", "app/.output/server/node_modules/vue/x.mjs", "app/node_modules/nuxt/dist/index.mjs", "app/nuxt.config.ts", "app/package.json"},
		},
		{
			// Built under Bun, Nitro's server calls Bun.serve.
			name: "bun preset keeps all of /app", files: bunPreset, start: "node .output/server/index.mjs", limits: tiny,
			wantArgv: []string{"/bin/sh", "-c", "exec node .output/server/index.mjs"}, wantNames: allNames,
		},
		{
			name: "no nitro.json keeps all of /app", files: noBuildInfo, start: "node .output/server/index.mjs", limits: tiny,
			wantArgv: []string{"/bin/sh", "-c", "exec node .output/server/index.mjs"}, wantNames: noBuildInfoNames,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limits := tt.limits
			archive := sharedRuntimeArtifactFixture(t, tt.files)
			config, layers, cleanup, err := loadLocalOCIArchiveContext(t.Context(), archive)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			manifest := api.AppManifest{Entrypoint: []string{"/bin/bash", "-c", tt.start}, Env: map[string]string{"NODE_ENV": "production"}}
			_, baseDiffIDs, err := h.runtimeBaseDiffIDs(t.Context(), RuntimeNode24, "")
			if err != nil {
				t.Fatal(err)
			}
			split := sharedRuntimeSplit{keepsApp: tt.release, plan: api.PlanFree, guestInitBytes: 1 << 20,
				limitsFor: func(api.Plan) (api.Limits, bool) { return limits, true }}
			got, err := h.sharedRuntimeAppLayersAt(t.Context(), RuntimeNode24, baseDiffIDs, archive, config, layers, &manifest, state.App{Type: state.AppTypeApp}, split)
			if err != nil {
				t.Fatal(err)
			}
			defer got.cleanup()
			if got.Reason != "" {
				t.Fatalf("reason = %q, want an /app layer", got.Reason)
			}
			if !slices.Equal(manifest.Entrypoint, tt.wantArgv) || manifest.Env["PATH"] != sharedruntime.RunnerPath {
				t.Fatalf("manifest = %+v, want %q on the runner path", manifest, tt.wantArgv)
			}
			if names := layerEntryNames(t, got.layers); !slices.Equal(names, tt.wantNames) {
				t.Fatalf("layer = %q\nwant %q", names, tt.wantNames)
			}
		})
	}
}

// spec: §4.6
// ADR-20261129100000: the size estimate counts what the staged tree will
// hold: a later layer's file replaces an earlier one, a whiteout removes a
// file or a directory, an opaque whiteout removes earlier layers' files in
// its directory, and a hardlink counts again at its target's size.
func TestAppLayerReportKeptSizes(t *testing.T) {
	r := &appLayerReport{trackSizes: true}
	note := func(layer int, h tar.Header) {
		r.layer = layer
		r.noteSize(&h)
	}
	note(0, tar.Header{Name: "app/a", Typeflag: tar.TypeReg, Size: 10})
	note(0, tar.Header{Name: "app/b", Typeflag: tar.TypeReg, Size: 20})
	note(0, tar.Header{Name: "app/node_modules/x/y.js", Typeflag: tar.TypeReg, Size: 100})
	note(0, tar.Header{Name: "app/node_modules/z.js", Typeflag: tar.TypeReg, Size: 100})
	note(0, tar.Header{Name: "app/cache/old", Typeflag: tar.TypeReg, Size: 50})
	note(1, tar.Header{Name: "app/a", Typeflag: tar.TypeReg, Size: 30})
	note(1, tar.Header{Name: "app/.wh.b", Typeflag: tar.TypeReg})
	note(1, tar.Header{Name: "app/.wh.node_modules", Typeflag: tar.TypeReg})
	note(1, tar.Header{Name: "app/node_modules/new.js", Typeflag: tar.TypeReg, Size: 7})
	note(1, tar.Header{Name: "app/cache/new", Typeflag: tar.TypeReg, Size: 5})
	note(1, tar.Header{Name: "app/cache/.wh..wh..opq", Typeflag: tar.TypeReg})
	note(1, tar.Header{Name: "app/a-link", Typeflag: tar.TypeLink, Linkname: "app/a"})
	note(1, tar.Header{Name: "app/dir", Typeflag: tar.TypeDir})
	got := map[string]int64{}
	for name, f := range r.keptSizes {
		got[name] = f.size
	}
	want := map[string]int64{"app/a": 30, "app/a-link": 30, "app/node_modules/new.js": 7, "app/cache/new": 5}
	if !maps.Equal(got, want) {
		t.Fatalf("keptSizes = %v, want %v", got, want)
	}
	if (sharedRuntimeSplit{}).overAppLayerCap(r) {
		t.Fatal("no plan is over the cap")
	}
	off := &appLayerReport{}
	off.noteSize(&tar.Header{Name: "app/a", Typeflag: tar.TypeReg, Size: 10})
	if off.keptSizes != nil {
		t.Fatal("sizes recorded without trackSizes")
	}
}

// spec: §4.6
// ADR-20261129100000: a hard link is one more directory entry in the staged
// image, not a second copy of its target, so the split's block estimate
// counts the file once. Extraction replaces a file instead of writing
// through it, so a link made before a later layer replaced its target
// still holds the old file, and both count.
func TestOverAppLayerCapCountsHardLinksOnce(t *testing.T) {
	// A fixed 256 MB app filesystem, whatever the plans hold.
	const capMB = 256
	limits := api.Limits{Plan: api.PlanFree, AppLayerMaxMB: capMB}
	split := sharedRuntimeSplit{
		plan:           api.PlanFree,
		guestInitBytes: 1 << 20,
		limitsFor:      func(api.Plan) (api.Limits, bool) { return limits, true },
	}
	// Each file alone fits; two of them do not.
	const big = (capMB * 2 / 3) << 20
	blob, link := "app/.output/server/blob", "app/.output/server/blob-link"
	type entry struct {
		layer int
		hdr   tar.Header
	}
	for _, tc := range []struct {
		name    string
		entries []entry
		over    bool
	}{
		{"file and its link", []entry{
			{0, tar.Header{Name: blob, Typeflag: tar.TypeReg, Size: big}},
			{0, tar.Header{Name: link, Typeflag: tar.TypeLink, Linkname: blob}},
		}, false},
		{"two files", []entry{
			{0, tar.Header{Name: blob, Typeflag: tar.TypeReg, Size: big}},
			{0, tar.Header{Name: link, Typeflag: tar.TypeReg, Size: big}},
		}, true},
		{"link kept after its target is replaced", []entry{
			{0, tar.Header{Name: blob, Typeflag: tar.TypeReg, Size: big}},
			{0, tar.Header{Name: link, Typeflag: tar.TypeLink, Linkname: blob}},
			{1, tar.Header{Name: blob, Typeflag: tar.TypeReg, Size: big}},
		}, true},
		{"link to the replacement", []entry{
			{0, tar.Header{Name: blob, Typeflag: tar.TypeReg, Size: 1}},
			{1, tar.Header{Name: blob, Typeflag: tar.TypeReg, Size: big}},
			{1, tar.Header{Name: link, Typeflag: tar.TypeLink, Linkname: blob}},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &appLayerReport{trackSizes: true}
			for _, e := range tc.entries {
				r.layer = e.layer
				r.noteSize(&e.hdr)
			}
			if got := split.overAppLayerCap(r); got != tc.over {
				t.Fatalf("overAppLayerCap = %v, want %v", got, tc.over)
			}
		})
	}
}

// spec: §4.6
// ADR-20261129100000: a Yarn Plug'n'Play Nitro app keeps the toolchain: its
// external dependencies resolve only through yarn's loader.
func TestSharedRuntimeAppLayersNitroYarnPnP(t *testing.T) {
	base := minimalConfigBytes()
	digest := digestFor(t, base)
	h := &Handler{
		oci:                   &minimalManifestPuller{manifest: oci.Manifest{Config: oci.Descriptor{Digest: digest}}, layers: map[string][]byte{digest: base}},
		deployBaseRefOverride: "ghcr.io/test/runner-node24@sha256:" + strings.Repeat("4", 64),
		log:                   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	files := map[string]string{
		"app/package.json":                   `{"scripts":{"start":"node .output/server/index.mjs"}}`,
		"app/.pnp.cjs":                       "loader",
		"app/.output/server/index.mjs":       "server",
		"app/.output/nitro.json":             `{"preset":"node-server"}`,
		"mise/installs/node/24.1.0/bin/node": "elf",
	}
	archive := sharedRuntimeArtifactFixture(t, files)
	config, layers, cleanup, err := loadLocalOCIArchiveContext(t.Context(), archive)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	manifest := api.AppManifest{Entrypoint: []string{"/bin/bash", "-c", "yarn start"}, Env: map[string]string{}}
	_, baseDiffIDs, err := h.runtimeBaseDiffIDs(t.Context(), RuntimeNode24, "")
	if err != nil {
		t.Fatal(err)
	}
	split := sharedRuntimeSplit{plan: api.PlanFree, guestInitBytes: 1 << 20,
		limitsFor: func(api.Plan) (api.Limits, bool) { return api.Limits{AppLayerMaxMB: 1}, true }}
	got, err := h.sharedRuntimeAppLayersAt(t.Context(), RuntimeNode24, baseDiffIDs, archive, config, layers, &manifest, state.App{Type: state.AppTypeApp}, split)
	if err != nil {
		t.Fatal(err)
	}
	defer got.cleanup()
	if got.Reason != sharedruntime.ReasonYarnPnP {
		t.Fatalf("reason = %q, want %q", got.Reason, sharedruntime.ReasonYarnPnP)
	}
}
