// adr: 20261230093736
package builderd

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgBuildPublishesBrowserSourceMaps(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	st := state.NewPgStore(pool)
	source := sourceMapBuildArchive(t, "", `{"version":1,"browser":[{"directory":"/app/.next/static","url_prefix":"/_next/static"}]}`)
	app, dep, build := seedSourceMapBuild(t, ctx, st, source, "browser")
	vm := &fakeVM{}
	handoff := true
	vm.waitHook = func() {
		dir := t.TempDir()
		vm.out.OCIImage = filepath.Join(dir, "image.tar")
		if err := os.WriteFile(vm.out.OCIImage, []byte("image fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		req := vm.lastRequest
		if len(req.IssueBrowserSourceMaps) == 0 || !handoff {
			return
		}
		f, err := os.Create(filepath.Join(dir, api.BuildIssueBrowserSourceMapsFile))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if err := issues.WriteBrowserMapHandoff(f, issues.BrowserMapBuild{BuildID: req.BuildID, DeploymentID: req.DeploymentID, SourceSHA256: req.SourceSHA256}, fstest.MapFS{
			"app/.next/static/a.js":     {Data: []byte("a()")},
			"app/.next/static/a.js.map": {Data: []byte(`{"version":3,"sources":["a.ts"],"names":[],"mappings":"AAAA"}`)},
			"app/.next/static/b.js":     {Data: []byte("b()")},
		}, req.IssueBrowserSourceMaps); err != nil {
			t.Fatal(err)
		}
	}
	notifier := completionNotifier(func(context.Context, string, string) error { return nil })
	b := New(st, notifier, vm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	deploy := func(appID string) (state.Deployment, state.Build) {
		t.Helper()
		next, err := st.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: dep.Kind, SourcePath: source, SourceBytes: dep.SourceBytes, LogPath: filepath.Join(t.TempDir(), "build.log")})
		if err != nil {
			t.Fatal(err)
		}
		queued, err := st.CreateBuild(ctx, next.ID, next.Kind, dep.SourceBytes, next.LogPath)
		if err != nil {
			t.Fatal(err)
		}
		return next, queued
	}
	check := func(name string, app state.App, dep state.Deployment, build state.Build, cacheHit bool, wantMaps int) {
		t.Helper()
		result, err := b.ProcessOne(ctx, build.ID)
		if err != nil || result.BuildID != build.ID || result.CacheHit != cacheHit {
			t.Fatalf("%s: result %+v, err %v", name, result, err)
		}
		maps, err := st.ListIssueBrowserSourceMaps(ctx, app.AccountID, app.ID, dep.ID)
		if err != nil || len(maps) != wantMaps || wantMaps > 0 && maps[0].Path != "/_next/static/a.js" {
			t.Fatalf("%s: maps %+v, err %v", name, maps, err)
		}
	}
	// Without a browser key no page can report an error.
	check("no key", app, dep, build, false, 0)
	if _, err := st.CreateIssueBrowserKey(ctx, app.AccountID, app.ID, api.IssueBrowserKeyPrefix+strings.Repeat("k", 43), api.CreateIssueBrowserKeyRequest{Name: "web", Environment: "production", AllowedOrigins: []string{"https://shop.example"}}); err != nil {
		t.Fatal(err)
	}
	// The image built before the key has no maps, so it is not reused.
	first, queued := deploy(app.ID)
	check("first with a key", app, first, queued, false, 1)
	second, queued := deploy(app.ID)
	check("cached image", app, second, queued, true, 1)

	// Another app of the account can reuse the image; it gets its own copy.
	sibling, err := st.CreateApp(ctx, state.App{AccountID: app.AccountID, Slug: "source-maps-sibling", Type: state.AppTypeApp, RAMMB: 256, IdleTimeoutS: 60, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st.CopyIssueBrowserSourceMaps(ctx, sibling.AccountID, sibling.ID, mustDeployment(t, ctx, st, sibling.ID, dep).ID, first.ID); err != nil || n != 1 {
		t.Fatalf("copied %d maps to the account's other app, err %v", n, err)
	}
	stranger, strangerDep, _ := seedSourceMapBuild(t, ctx, st, source, "stranger")
	if n, err := st.CopyIssueBrowserSourceMaps(ctx, stranger.AccountID, stranger.ID, strangerDep.ID, first.ID); err != nil || n != 0 {
		t.Fatalf("copied %d of another account's maps, err %v", n, err)
	}

	// A builder that collected nothing does not fail the deployment.
	handoff = false
	source = sourceMapBuildArchive(t, "", `{"version":1,"browser":[{"directory":"/app/dist"}]}`)
	missing, queued := deploy(app.ID)
	check("no handoff", app, missing, queued, false, 0)
}

func mustDeployment(t *testing.T, ctx context.Context, st *state.PgStore, appID string, like state.Deployment) state.Deployment {
	t.Helper()
	dep, err := st.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: like.Kind, SourcePath: like.SourcePath, SourceBytes: like.SourceBytes, LogPath: filepath.Join(t.TempDir(), "build.log")})
	if err != nil {
		t.Fatal(err)
	}
	return dep
}
