//go:build metal

// upstream_shared_base_metal_test.go — ADR-20261205152258 native acceptance:
// a Free-plan customer image FROM node:22-alpine deploys as its own layer over
// a shared node:22-alpine drive0, cold boots, serves, parks and wakes from its
// snapshot. The harness registry serves a byte-for-byte copy of the real
// linux/amd64 image (pulled through mirror.gcr.io) and imaged's upstream
// catalog is re-homed onto it (FAAS_TEST_UPSTREAM_BASE_REGISTRY).
//
// Build tag: metal. Requires /dev/kvm + root, FAAS_TEST_KERNEL,
// FAAS_BUILDER_BASE_PATH and FAAS_E2E_REAL_IMAGES=1 (it pulls the image).

package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

const upstreamNodeServer = `const http = require("http");
http.createServer((req, res) => {
  res.setHeader("Content-Type", "application/json");
  res.end(JSON.stringify({ok: "upstream-ok", node: process.version}));
}).listen(Number(process.env.PORT), "0.0.0.0");
`

// adr: 20261205152258 — a customer image over a shared upstream base boots and wakes.
func TestUpstreamSharedBaseMetal(t *testing.T) {
	if os.Getenv("FAAS_E2E_REAL_IMAGES") != "1" {
		t.Skip("FAAS_E2E_REAL_IMAGES unset; this acceptance copies node:22-alpine from Docker Hub")
	}
	if os.Getenv("FAAS_TEST_KERNEL") == "" || os.Getenv("FAAS_BUILDER_BASE_PATH") == "" {
		t.Skip("FAAS_TEST_KERNEL or FAAS_BUILDER_BASE_PATH unset")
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

	copyCtx, copyCancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer copyCancel()
	node, err := e2etest.CopyUpstreamImage(copyCtx, "docker.io/library/node:22-alpine", []string{"mirror.gcr.io"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := node.Derive(map[string]string{"app/server.js": upstreamNodeServer}, []string{"node", "/app/server.js"})
	if err != nil {
		t.Fatal(err)
	}

	const slug = "upstream-node"
	registry := e2etest.NewFakeRegistry()
	t.Cleanup(func() { registry.Close() })
	builderImg, _ := e2etest.HelloImage("onebox-faas/builder-base", "")
	e2etest.OverrideBuilderBase(t, registry.AddImage("onebox-faas/builder-base", builderImg))
	deployBaseImg, _ := e2etest.BaseLayerImage("onebox-faas/deploy-base", slug)
	_ = registry.AddImage("onebox-faas/deploy-base", deployBaseImg)
	e2etest.OverrideDeployBase(t, registry.Host()+"/onebox-faas/deploy-base:latest")
	_ = registry.AddImage("library/node", node.Image())
	appRef := registry.AddImage("customer/"+slug, app)

	h := e2etest.Start(t, pool, e2etest.DeployWake, imaged.TestUpstreamBaseRegistryEnv+"="+registry.Host())
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})
	releaseUpstreamSharedBases(t, state.NewPgStore(pool))
	key := h.SeedAccount(context.Background(), api.PlanFree)

	falsy := false
	if got := postOK(t, h, key, "/v1/apps", api.CreateAppRequest{Slug: slug, Type: "app", RequireAuthn: &falsy}); got != http.StatusCreated {
		t.Fatalf("create app: status=%d", got)
	}
	appID := mustGetAppID(t, h, key, slug)
	if body, code := doReq(t, h, key, http.MethodPatch, "/v1/apps/"+slug, map[string]any{
		"require_authn": false, "public_auth": map[string]any{"mode": "open"},
	}); code != http.StatusOK {
		t.Fatalf("open public auth: %d %s", code, body)
	}
	body, status := doReq(t, h, key, http.MethodPost, "/v1/apps/"+slug+"/deployments",
		api.CreateDeploymentRequest{Image: appRef, Overrides: &api.CreateDeploymentOverrides{Port: 8080}})
	if status != http.StatusAccepted {
		t.Fatalf("create deployment: status=%d body=%s", status, body)
	}
	depID := parseImageDeployment(t, body)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if _, err := e2etest.WaitForDeploymentLive(ctx, t, pool, depID, 14*time.Minute); err != nil {
		t.Fatalf("deployment did not reach live: %v", err)
	}
	runtimeBase := deploymentRuntimeBase(t, pool, depID)
	if !strings.HasPrefix(runtimeBase, "upstream-node22-alpine-") {
		t.Fatalf("runtime_base = %q, want the shared node22-alpine base (the image went full-rootfs)", runtimeBase)
	}

	host := slug + ".apps.test.example"
	check := func(what string) {
		var got struct{ OK, Node string }
		raw := getOK(t, h, host, what)
		if err := json.Unmarshal(raw, &got); err != nil || got.OK != "upstream-ok" || !strings.HasPrefix(got.Node, "v22.") {
			t.Fatalf("%s: body %q (%v)", what, raw, err)
		}
	}
	check("GET")

	// Scale to zero and wake from the snapshot over the shared base.
	setAppIdleTimeout(t, h, key, slug, api.IdleTimeoutFloorSeconds)
	parkCtx, parkCancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer parkCancel()
	if _, err := e2etest.WaitForInstanceState(parkCtx, t, pool, appID, state.StateParked, 290*time.Second); err != nil {
		t.Fatalf("did not scale to zero: %v", err)
	}
	woke := time.Now()
	check("wake GET")
	t.Logf("served after waking in %s over %s", time.Since(woke).Round(time.Millisecond), runtimeBase)
	parkApp(t, h, key, slug)
}

func deploymentRuntimeBase(t *testing.T, pool *pgxpool.Pool, depID string) string {
	t.Helper()
	var base string
	if err := pool.QueryRow(t.Context(), `SELECT runtime_base FROM deployments WHERE id = $1`, depID).Scan(&base); err != nil {
		t.Fatalf("read runtime_base: %v", err)
	}
	return base
}

// releaseUpstreamSharedBases turns the upstream_shared_bases flag on for
// every account and waits until imaged has applied it.
func releaseUpstreamSharedBases(t *testing.T, s *state.PgStore) {
	t.Helper()
	value, err := json.Marshal(platformflags.Definition{Enabled: true, Default: true})
	if err != nil {
		t.Fatal(err)
	}
	key := platformflags.ConfigKey(platformflags.UpstreamSharedBases)
	row, err := s.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: key, Scope: state.RuntimeConfigScopeGlobal,
		DesiredValue: value, ApplyMode: state.RuntimeConfigApplyHot, ActorID: uuid.NewString(), Reason: "upstream shared base acceptance"})
	if err != nil {
		t.Fatalf("release %s: %v", platformflags.UpstreamSharedBases, err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; {
		receipts, err := s.ListRuntimeConfigApplyReceipts(t.Context(), []string{key})
		if err != nil {
			t.Fatalf("read apply receipts: %v", err)
		}
		for _, r := range receipts {
			if r.Daemon == "imaged" && r.Status == state.RuntimeConfigReceiptApplied && r.Version >= row.Version {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("imaged did not apply %s version %d within 30 s: %+v", key, row.Version, receipts)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
