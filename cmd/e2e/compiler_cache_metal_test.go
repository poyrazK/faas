//go:build metal

// compiler_cache_metal_test.go — ADR-20270102110000 on a real Firecracker
// stack, with builderd's FAAS_BUILD_COMPILER_CACHE on and the cache export
// deferred, as in production. Two deploys of one Rust app whose source files
// all carry the same date, as the CLI uploads them:
//
//	deploy #1  → the export VM packs Cargo's output beside the dependency cache
//	deploy #2  → the build unpacks it, reuses the compiled dependency, and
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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
)

func rustFixture(t *testing.T, body string) []byte {
	t.Helper()
	return buildTarGz(t, map[string]string{
		"Cargo.toml": "[package]\nname = \"web\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\nitoa = \"=1.0.15\"\n",
		"src/main.rs": `use std::io::{BufRead, BufReader, Write};
fn main() {
    let port = std::env::var("PORT").unwrap_or("8080".into());
    for stream in std::net::TcpListener::bind(format!("0.0.0.0:{port}")).unwrap().incoming().flatten() {
        let mut reader = BufReader::new(&stream);
        let mut line = String::new();
        while reader.read_line(&mut line).unwrap_or(0) > 2 { line.clear(); }
        let body = "` + body + `";
        let _ = write!(&stream, "HTTP/1.1 200 OK\r\ncontent-length: {}\r\nconnection: close\r\n\r\n{body}", itoa::Buffer::new().format(body.len()));
    }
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

	const slug = "rustkept"
	public := false
	if got := postOK(t, h, key, "/v1/apps", api.CreateAppRequest{Slug: slug, Type: "app", RequireAuthn: &public}); got != http.StatusCreated {
		t.Fatalf("create app %s: status=%d", slug, got)
	}
	if _, status := doReq(t, h, key, http.MethodPatch, "/v1/apps/"+slug, api.UpdateAppRequest{RequireAuthn: &public,
		PublicAuth: &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen}}); status != http.StatusOK {
		t.Fatalf("open app auth %s: status=%d", slug, status)
	}
	first := deploySourceAndWait(t, h, pool, key, slug, rustFixture(t, "first"))
	waitForNoBuildDrives(t, driveDir)
	archives, err := filepath.Glob(filepath.Join(driveDir, "dev-dependency-cache", "*", api.BuildCompilerCachePrefix+"*"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("archives = %v, %v; first build log:\n%s", archives, err, deploymentBuildLog(t, pool, first.deploymentID))
	}
	if info, err := os.Stat(archives[0]); err != nil || info.Size() == 0 {
		t.Fatalf("archive is empty: %v, %v", info, err)
	}

	second := deploySourceAndWait(t, h, pool, key, slug, rustFixture(t, "second"))
	log := deploymentBuildLog(t, pool, second.deploymentID)
	if !strings.Contains(log, "Restored compiler output of the last build") || strings.Contains(log, "Compiling itoa") {
		t.Errorf("second build did not reuse the compiled dependency; build log:\n%s", log)
	}
	url := gatewayAppURL(h, slug)
	if body, status := doGetWithHost(t, h.HTTPClient(), url, slug+".apps.test.example", sourceDeployCtxTimeout()); status != http.StatusOK || string(body) != "second" {
		t.Errorf("after an edit the app serves %d %q, want \"second\"", status, body)
	}
	waitForNoBuildDrives(t, driveDir)
}
