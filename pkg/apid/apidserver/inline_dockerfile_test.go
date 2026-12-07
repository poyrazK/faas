// adr: 20261207190000
package apidserver_test

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func writeInlineTestSource(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []interface{ Close() error }{tw, gz, f} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// An app with an inline Dockerfile is checked against that text, not the
// source's own Dockerfile, which its build never reads.
func TestScanForAppStatefulShapeAtRoot(t *testing.T) {
	source := writeInlineTestSource(t, map[string]string{"Dockerfile": "FROM node:22\nVOLUME /var/lib/data\n", "server.js": "x"})
	plain := state.App{}
	if prob := apidserver.ScanForAppStatefulShapeAtRoot(source, false, "", "", plain); prob == nil {
		t.Fatal("source Dockerfile VOLUME not refused for an app without an inline Dockerfile")
	}
	clean := state.App{Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{Inline: "FROM node:22\n"}}}
	if prob := apidserver.ScanForAppStatefulShapeAtRoot(source, false, "", "", clean); prob != nil {
		t.Fatalf("clean inline Dockerfile refused for the unused source Dockerfile: %+v", prob)
	}
	datastore := state.App{Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{Inline: "FROM redis:7\n"}}}
	if prob := apidserver.ScanForAppStatefulShapeAtRoot(source, false, "", "", datastore); prob == nil || !strings.Contains(prob.Detail, "datastore") {
		t.Fatalf("datastore inline Dockerfile = %+v, want refused", prob)
	}
	dataDir := writeInlineTestSource(t, map[string]string{"data/app.sqlite": "SQLite format 3\x00", "server.js": "x"})
	if prob := apidserver.ScanForAppStatefulShapeAtRoot(dataDir, false, "", "", clean); prob == nil {
		t.Fatal("the source's database file is not checked for an inline Dockerfile app")
	}
}

// Every source deploy path builds the app's inline Dockerfile when the
// source declares no gregale.yaml build of its own.
func TestResolveSourceDockerfileBuildInline(t *testing.T) {
	source := writeInlineTestSource(t, map[string]string{"server.js": "x"})
	inline := &api.DockerfileBuildOptions{Inline: "FROM node:22\n", Target: ""}
	path, options, ok, prob := apidserver.ResolveSourceDockerfileBuildOptions(source, state.App{Manifest: state.AppManifest{DockerfileBuild: inline}})
	if prob != nil || !ok || path != "" || options.InlineDockerfile() != inline.Inline {
		t.Fatalf("resolved %q %+v ok=%v prob=%+v, want the app's inline Dockerfile", path, options, ok, prob)
	}
	for name, app := range map[string]state.App{
		"no inline":     {Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{Target: "web"}}},
		"image service": {Manifest: state.AppManifest{DockerfileBuild: inline, ProjectImage: "nginx:1"}},
		"function":      {Type: state.AppTypeFunction, Manifest: state.AppManifest{DockerfileBuild: inline}},
	} {
		if _, options, ok, prob := apidserver.ResolveSourceDockerfileBuildOptions(source, app); prob != nil || ok || options != nil {
			t.Fatalf("%s: resolved %+v ok=%v prob=%+v, want no source build", name, options, ok, prob)
		}
	}
}

// A Compose inline Dockerfile gets the accept-time stateless checks a source
// Dockerfile gets, though no scan of the source reads it.
func TestInlineDockerfileProblem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options *api.DockerfileBuildOptions
		want    string
	}{
		{"no options", nil, ""},
		{"no inline Dockerfile", &api.DockerfileBuildOptions{Target: "web"}, ""},
		{"clean", &api.DockerfileBuildOptions{Inline: "FROM node:22\nCMD [\"node\", \"server.js\"]\n"}, ""},
		{"datastore", &api.DockerfileBuildOptions{Inline: "FROM postgres:17\n"}, "datastore"},
		{"volume", &api.DockerfileBuildOptions{Inline: "FROM node:22\nVOLUME /data\n"}, "VOLUME /data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prob := apidserver.InlineDockerfileProblem(tc.options)
			if tc.want == "" {
				if prob != nil {
					t.Fatalf("problem = %+v, want none", prob)
				}
				return
			}
			if prob == nil || prob.Code != api.CodeStatelessOnlyViolation || !strings.Contains(prob.Detail, tc.want) {
				t.Fatalf("problem = %+v, want a stateless refusal naming %q", prob, tc.want)
			}
		})
	}
}
