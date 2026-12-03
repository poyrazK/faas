//go:build metal

// node_trace_real_apps_metal_test.go — ADR-20261130205742 measurement: real
// open-source Node apps built for real in builder microVMs, each deployed
// with the dependency trace and again with `trace_dependencies: false`. It
// logs both app layers, the smallest plan each fits, and what the traced app
// answers. Opt-in: FAAS_E2E_NODE_TRACE_APPS names a directory whose
// subdirectories are app sources; node_modules and top-level build output
// are left out. A subdirectory's gregale.yaml and .env ship with it.
package e2e_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// realAppSkipTop are build outputs and caches at an app's top level.
var realAppSkipTop = map[string]bool{
	".git": true, "build": true, "dist": true, ".output": true, ".svelte-kit": true,
	".react-router": true, ".astro": true, ".cache": true, ".nuxt": true, ".next": true,
}

func realAppSource(t *testing.T, root string, replace map[string]string) []byte {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == "node_modules" || (!strings.Contains(rel, "/") && realAppSkipTop[rel]) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasSuffix(rel, ".log") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = string(body)
		return nil
	})
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	for path, body := range replace {
		files[path] = body
	}
	files["faas-build-token"] = filepath.Base(root) + time.Now().UTC().Format(time.RFC3339Nano) + "\n"
	return buildTarGz(t, files)
}

// smallestPlanFor names the smallest plan whose app layer cap holds bytes.
func smallestPlanFor(bytes int64) string {
	for _, p := range api.Plans {
		if l, ok := api.LimitsFor(p); ok && bytes <= int64(l.AppLayerMaxMB)<<20 {
			return string(p)
		}
	}
	return "none"
}

// startReleaseHarness starts the shared-runtime harness with release
// commands on: apid accepts them, imaged runs them as app tasks, and the
// host keys those tasks need exist.
func startReleaseHarness(t *testing.T) (*e2etest.Harness, *pgxpool.Pool) {
	t.Helper()
	if os.Getenv("FAAS_TEST_KERNEL") == "" || os.Getenv("FAAS_BUILDER_BASE_PATH") == "" {
		t.Skip("FAAS_TEST_KERNEL or FAAS_BUILDER_BASE_PATH unset")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil {
		t.Skipf("/dev/kvm not available: %v", err)
	}
	pool := pgtest.OpenMigrated(t)
	if pool == nil {
		t.Skip("no test Postgres")
	}
	if err := dbMigrateUp(t, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	registry := e2etest.NewFakeRegistry()
	t.Cleanup(registry.Close)
	builderImg, _ := e2etest.HelloImage("onebox-faas/builder-base", "")
	e2etest.OverrideBuilderBase(t, registry.AddImage("onebox-faas/builder-base", builderImg))
	deployBaseImg, _ := e2etest.BaseLayerImage("onebox-faas/deploy-base", "unused")
	_ = registry.AddImage("onebox-faas/deploy-base", deployBaseImg)
	e2etest.OverrideDeployBase(t, registry.Host()+"/onebox-faas/deploy-base:latest")

	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	keys := t.TempDir()
	for _, name := range []string{"host.age", "fleet.age"} {
		if err := secretbox.WriteHostKeyAtPath(filepath.Join(keys, name), identity); err != nil {
			t.Fatal(err)
		}
	}
	public := filepath.Join(keys, "host.age.pub")
	if err := secretbox.WriteRecipientFile(public, identity); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(keys, "host.age")
	h := e2etest.Start(t, pool, e2etest.All,
		"FAAS_RELEASE_PHASE_ENABLED=1", "FAAS_APP_TASK_DISPATCH=1",
		"FAAS_HOST_KEY_PATH="+private, "FAAS_HOST_AGE_IDENTITY_PATH="+private,
		"FAAS_HOST_AGE_RECIPIENT_PATH="+public, "FAAS_FLEET_AGE_RECIPIENT_PATH="+public)
	t.Cleanup(func() { h.DumpLogs(t) })
	return h, pool
}

func TestNodeTraceRealAppsMetal(t *testing.T) {
	dir := os.Getenv("FAAS_E2E_NODE_TRACE_APPS")
	if dir == "" {
		t.Skip("FAAS_E2E_NODE_TRACE_APPS is not set")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read FAAS_E2E_NODE_TRACE_APPS: %v", err)
	}
	var apps []string
	for _, e := range entries {
		if e.IsDir() {
			apps = append(apps, e.Name())
		}
	}
	sort.Strings(apps)
	h, pool := startReleaseHarness(t)
	var summary []string
	for i, name := range apps {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(dir, name)
			yaml, _ := os.ReadFile(filepath.Join(root, "gregale.yaml"))
			// Scale's 2 GB cap holds every untraced layer, so both deploys
			// measure instead of failing app_layer_too_large.
			app := addSharedRuntimeApp(t, h, pool, api.PlanScale, fmt.Sprintf("real-%d", i))
			traced := app.deploy(t, realAppSource(t, root, nil), fmt.Sprintf("dddddddd-0000-4000-8000-%012d", 2*i), sharedBaseStallWindow, sharedBaseCeiling)
			body, _, status := doGetWithHostCapturingWakeID(t, h.HTTPClient(), h.GatewayURL+"/", app.slug+".apps.test.example", 3*time.Minute)
			t.Logf("%s traced: runtime_base=%q app layer=%d MB (fits %s); GET / = %d %q", name, traced.RuntimeBase,
				traced.RootfsBytes>>20, smallestPlanFor(traced.RootfsBytes), status, tailString(string(body), 200))
			for _, line := range strings.Split(deploymentBuildLog(t, pool, traced.ID), "\n") {
				if strings.Contains(line, "dependency trace") || strings.Contains(line, "shared runtime:") {
					t.Logf("%s build log: %s", name, line)
				}
			}
			if status != 200 {
				rows, err := pool.Query(t.Context(), `select message from (select message, occurred_at from log_events
					where app_id = $1 and source in ('runtime', 'deploy') order by occurred_at desc limit 40) l order by occurred_at`, app.appID)
				if err == nil {
					for rows.Next() {
						var msg string
						if rows.Scan(&msg) == nil {
							t.Logf("%s app log: %s", name, tailString(msg, 400))
						}
					}
					rows.Close()
				}
			}

			full := app.deploy(t, realAppSource(t, root, map[string]string{"gregale.yaml": string(yaml) + "\ntrace_dependencies: false\n"}),
				fmt.Sprintf("dddddddd-0000-4000-8000-%012d", 2*i+1), sharedBaseStallWindow, sharedBaseCeiling)
			fullBody, _, fullStatus := doGetWithHostCapturingWakeID(t, h.HTTPClient(), h.GatewayURL+"/", app.slug+".apps.test.example", 3*time.Minute)
			t.Logf("%s untraced: runtime_base=%q app layer=%d MB (fits %s); GET / = %d %q", name, full.RuntimeBase,
				full.RootfsBytes>>20, smallestPlanFor(full.RootfsBytes), fullStatus, tailString(string(fullBody), 200))
			summary = append(summary, fmt.Sprintf("%s: traced %d MB (%s, GET / %d) vs untraced %d MB (%s)", name,
				traced.RootfsBytes>>20, smallestPlanFor(traced.RootfsBytes), status, full.RootfsBytes>>20, smallestPlanFor(full.RootfsBytes)))
		})
	}
	for _, line := range summary {
		t.Logf("summary %s", line)
	}
}
