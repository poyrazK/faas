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
		"app/.output/nitro.json":                    "{}",
		"mise/installs/node/24.1.0/bin/node":        "elf",
	}
	outputNames := []string{"app/.output/nitro.json", "app/.output/public/_nuxt/entry.js", "app/.output/server/index.mjs", "app/.output/server/node_modules/vue/x.mjs", "app/package.json"}
	allNames := append(slices.Clone(outputNames), "app/node_modules/nuxt/dist/index.mjs", "app/nuxt.config.ts")
	slices.Sort(allNames)
	withStartScript := maps.Clone(nuxt)
	withStartScript["app/package.json"] = `{"scripts":{"build":"nuxt build","start":"node .output/server/index.mjs"},"dependencies":{"nuxt":"^4.2.0"}}`
	noServer := maps.Clone(nuxt)
	delete(noServer, "app/.output/server/index.mjs")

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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limits := tt.limits
			restore := appLayerLimitsFor
			appLayerLimitsFor = func(api.Plan) (api.Limits, bool) { return limits, true }
			t.Cleanup(func() { appLayerLimitsFor = restore })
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
			split := sharedRuntimeSplit{keepsApp: tt.release, plan: api.PlanFree, guestInitBytes: 1 << 20}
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
// ADR-20261129100000: the size estimate counts what the app layer would hold:
// a later layer's file replaces an earlier one and a whiteout removes one.
func TestAppLayerReportKeptSizes(t *testing.T) {
	r := &appLayerReport{}
	r.noteSize(&tar.Header{Name: "app/a", Typeflag: tar.TypeReg, Size: 10})
	r.noteSize(&tar.Header{Name: "app/b", Typeflag: tar.TypeReg, Size: 20})
	r.noteSize(&tar.Header{Name: "app/a", Typeflag: tar.TypeReg, Size: 30})
	r.noteSize(&tar.Header{Name: "app/.wh.b", Typeflag: tar.TypeReg})
	r.noteSize(&tar.Header{Name: "app/dir", Typeflag: tar.TypeDir})
	if want := map[string]int64{"app/a": 30}; !maps.Equal(r.keptSizes, want) {
		t.Fatalf("keptSizes = %v, want %v", r.keptSizes, want)
	}
	if (sharedRuntimeSplit{}).overAppLayerCap(r) {
		t.Fatal("no plan is over the cap")
	}
}
