//go:build metal

// compiler_cache_metal_test.go — ADR-20270102110000 on a real Firecracker
// stack, with builderd's FAAS_BUILD_COMPILER_CACHE on and the cache export
// deferred, as in production. Two deploys of one Go app:
//
//	deploy #1  → the export VM packs Go's build cache beside the dependency cache
//	deploy #2  → the build unpacks it, reuses the compiled packages, and
//	             still serves the edited source
package e2e_test

// adr: 20270102110000

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
)

// goFixture needs no module, so the standard library is all its compiler
// output. `-v` makes Go name every package it compiles, not those it reuses.
func goFixture(t *testing.T, body string) []byte {
	t.Helper()
	return buildTarGz(t, map[string]string{
		"go.mod":        "module web\n\ngo " + templates.GoToolchainVersion + "\n",
		"railpack.json": `{"steps":{"build":{"variables":{"GOFLAGS":"-v"}}}}`,
		"main.go": `package main

import (
	"io"
	"log"
	"net/http"
	"os"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "` + body + `") })
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}
`,
	})
}

func TestCompilerCacheMetal(t *testing.T) {
	if os.Getenv("FAAS_TEST_KERNEL") == "" || os.Getenv("FAAS_BUILDER_BASE_PATH") == "" {
		t.Skip("FAAS_TEST_KERNEL / FAAS_BUILDER_BASE_PATH unset; skipping metal compiler cache test")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil {
		t.Skipf("/dev/kvm not available: %v", err)
	}
	pool := pgtest.OpenMigrated(t)
	if pool == nil {
		return
	}
	if err := dbMigrateUp(t, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	h := e2etest.Start(t, pool, e2etest.All, builderd.DeferCacheExportEnv+"=1", builderd.CompilerCacheEnv+"=1")
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})
	key := h.SeedAccount(context.Background(), api.PlanPro)
	driveDir := filepath.Join(h.TmpDir, "drive")

	const slug = "gokept"
	public := false
	if got := postOK(t, h, key, "/v1/apps", api.CreateAppRequest{Slug: slug, Type: "app", RequireAuthn: &public}); got != http.StatusCreated {
		t.Fatalf("create app %s: status=%d", slug, got)
	}
	if _, status := doReq(t, h, key, http.MethodPatch, "/v1/apps/"+slug, api.UpdateAppRequest{RequireAuthn: &public,
		PublicAuth: &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen}}); status != http.StatusOK {
		t.Fatalf("open app auth %s: status=%d", slug, status)
	}
	first := deploySourceAndWait(t, h, pool, key, slug, goFixture(t, "first"))
	if log := deploymentBuildLog(t, pool, first.deploymentID); !strings.Contains(log, "net/http") {
		t.Fatalf("first build names no compiled package, so reuse cannot be seen; build log:\n%s", log)
	}
	waitForNoBuildDrives(t, driveDir)
	archives, err := filepath.Glob(filepath.Join(driveDir, "dev-dependency-cache", "*", api.BuildCompilerCachePrefix+"*"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("archives = %v, %v; first build log:\n%s", archives, err, deploymentBuildLog(t, pool, first.deploymentID))
	}
	if info, err := os.Stat(archives[0]); err != nil || info.Size() == 0 {
		t.Fatalf("archive is empty: %v, %v", info, err)
	}

	second := deploySourceAndWait(t, h, pool, key, slug, goFixture(t, "second"))
	log := deploymentBuildLog(t, pool, second.deploymentID)
	if !strings.Contains(log, "Restored compiler output of the last build") || strings.Contains(log, "net/http") {
		t.Errorf("second build did not reuse the compiled packages; build log:\n%s", log)
	}
	url := gatewayAppURL(h, slug)
	if body, status := doGetWithHost(t, h.HTTPClient(), url, slug+".apps.test.example", sourceDeployCtxTimeout()); status != http.StatusOK || string(body) != "second" {
		t.Errorf("after an edit the app serves %d %q, want \"second\"", status, body)
	}
	waitForNoBuildDrives(t, driveDir)
}
