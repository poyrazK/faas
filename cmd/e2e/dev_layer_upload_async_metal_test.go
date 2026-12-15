//go:build metal

// dev_layer_upload_async_metal_test.go — ADR-20261204195146 on a real
// Firecracker stack: with dev_layer_upload_async_enabled on, a developer
// deployment's layer is handed off from the owner node's cache before its
// upload to the shared store, the deployment goes live from its prime, the
// background upload finishes and clears the pending record, and the app
// still wakes after it parks.
package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDevLayerUploadAsyncMetal(t *testing.T) {
	if os.Getenv("FAAS_TEST_KERNEL") == "" || os.Getenv("FAAS_BUILDER_BASE_PATH") == "" {
		t.Skip("FAAS_TEST_KERNEL / FAAS_BUILDER_BASE_PATH unset; skipping metal developer layer upload test")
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
	ctx := context.Background()
	// Both settings are in place before the daemons start; their watchers
	// apply them at the initial reconcile.
	for _, key := range []string{runtimeconfig.KeyDevPrimeServes, runtimeconfig.KeyDevLayerUploadAsync} {
		if _, err := pool.Exec(ctx, `insert into runtime_config_entries (id, config_key, scope, scope_id, desired_value, apply_mode, status)
			values ($1, $2, 'global', '', 'true'::jsonb, 'hot', 'pending')
			on conflict (config_key, scope, scope_id) do update set desired_value = excluded.desired_value`,
			uuid.NewString(), key); err != nil {
			t.Fatalf("enable %s: %v", key, err)
		}
	}
	registry := e2etest.NewFakeRegistry()
	t.Cleanup(func() { registry.Close() })
	builderImg, _ := e2etest.HelloImage("onebox-faas/builder-base", "")
	e2etest.OverrideBuilderBase(t, registry.AddImage("onebox-faas/builder-base", builderImg))
	deployBaseImg, _ := e2etest.BaseLayerImage("onebox-faas/deploy-base", "dev layer async base")
	_ = registry.AddImage("onebox-faas/deploy-base", deployBaseImg)
	e2etest.OverrideDeployBase(t, registry.Host()+"/onebox-faas/deploy-base:latest")

	// The hand-off needs what a compute node has: a node cache in front of
	// the shared store and a node name imaged can match to the app's owner.
	// A named node accepts only digest-pinned runtime bases.
	cacheDir := filepath.Join(t.TempDir(), "node-cache")
	env := append(pinnedRuntimeBaseEnv(t),
		"FAAS_STORAGE_CACHE_DIR="+cacheDir,
		"FAAS_E2E_IMAGED_NODE_NAME="+state.DefaultLocalNodeName)
	h := e2etest.Start(t, pool, e2etest.All, env...)
	defer h.DumpLogs(t)
	key := h.SeedAccount(ctx, api.PlanPro)

	sessionBody, status := doReq(t, h, key, http.MethodPut, "/v1/dev/sessions/devlayer", api.UpsertDevSessionRequest{WorkspaceID: devLoopWorkspace})
	if status != http.StatusCreated {
		t.Fatalf("dev session: status %d body %s", status, sessionBody)
	}
	var session api.DevSessionResponse
	if err := json.Unmarshal(sessionBody, &session); err != nil {
		t.Fatal(err)
	}
	slug := session.App.Slug
	t.Cleanup(func() {
		if _, status := doReq(t, h, key, http.MethodPost, "/v1/apps/"+slug+"/park", nil); status != http.StatusNoContent {
			t.Errorf("cleanup park: status %d", status)
		}
	})
	host := slug + ".apps.test.example"
	falsy := false
	if _, status := doReq(t, h, key, http.MethodPatch, "/v1/apps/"+slug, api.UpdateAppRequest{RequireAuthn: &falsy,
		PublicAuth: &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen}}); status != http.StatusOK {
		t.Fatalf("open app auth: status %d", status)
	}

	first := postDevSource(t, h, key, slug, devLoopFixture(t, "dev layer v1"))
	uploadRow := func(t *testing.T) (string, bool) {
		t.Helper()
		var st string
		err := pool.QueryRow(ctx, `select state from deployment_layer_uploads where deployment_id = $1`, first.ID).Scan(&st)
		if err != nil {
			return "", false
		}
		return st, true
	}
	t.Run("live-before-upload-settles", func(t *testing.T) {
		wctx, cancel := context.WithTimeout(ctx, sourceDeployCtxTimeout())
		defer cancel()
		if _, _, err := e2etest.WaitForSourceDeployment(wctx, t, pool, first.ID, e2etest.DefaultBuildStallWindow, e2etest.DefaultBuildCeiling); err != nil {
			t.Fatalf("first sync did not go live: %v", err)
		}
		if got := devLoopBody(t, h, host); got != "dev layer v1" {
			t.Fatalf("body = %q, want v1", got)
		}
	})
	t.Run("background-upload-clears-record", func(t *testing.T) {
		deadline := time.Now().Add(3 * time.Minute)
		for !strings.Contains(h.DaemonLogs("imaged"), "imaged: developer layer uploaded") {
			if time.Now().After(deadline) {
				t.Fatal("imaged never logged a developer layer upload: the layer took the synchronous path " +
					"(no node cache, no owner match, or the setting was off)")
			}
			time.Sleep(2 * time.Second)
		}
		deadline = time.Now().Add(time.Minute)
		for {
			st, ok := uploadRow(t)
			if !ok {
				break
			}
			if st == string(state.DeploymentLayerLost) {
				t.Fatal("deployment_layer_uploads state = lost; want the record cleared after the upload")
			}
			if time.Now().After(deadline) {
				t.Fatalf("deployment_layer_uploads still %q a minute after the upload log", st)
			}
			time.Sleep(time.Second)
		}
	})
	t.Run("wake-after-park", func(t *testing.T) {
		setAppIdleTimeout(t, h, key, slug, api.IdleTimeoutFloorSeconds)
		// Parked means the idle park's capture finished: a snapshot exists and
		// no instance is still live or capturing. Probing while it captures
		// races a cold boot against the test's request timeout.
		deadline := time.Now().Add(4 * time.Minute)
		for {
			var snaps, busy int
			if err := pool.QueryRow(ctx, `select (select count(*) from snapshots where deployment_id = $1),
				(select count(*) from instances where deployment_id = $1 and state in ('running','waking','cold_booting','snapshotting','draining'))`,
				first.ID).Scan(&snaps, &busy); err != nil {
				t.Fatalf("park state: %v", err)
			}
			if snaps > 0 && busy == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("app not parked 4 min after going idle (snapshots=%d, live or capturing=%d)", snaps, busy)
			}
			time.Sleep(2 * time.Second)
		}
		if got := devLoopBody(t, h, host); got != "dev layer v1" {
			t.Fatalf("body after park = %q, want v1", got)
		}
	})
}

// pinnedRuntimeBaseEnv pins every runtime base, and the minimal fallback, to
// the digest its tag serves now, as a compute node's manifest does: imaged and
// vmmd refuse tag-only bases on a named node. It skips the test on a host
// that cannot resolve the real bases (the fake-registry override is refused
// on a named node too).
func pinnedRuntimeBaseEnv(t *testing.T) []string {
	t.Helper()
	if !e2etest.HasRealBuilderBase() {
		t.Skip("named-node e2e needs real runtime bases it can pin by digest")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client := oci.NewRegistryClient()
	pin := func(envKey, ref string) string {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			ref = v
		}
		if parsed, err := oci.ParseReference(ref); err == nil && parsed.Digest != "" {
			return envKey + "=" + ref
		}
		res, err := client.ResolveImage(ctx, ref, nil)
		if err != nil {
			t.Fatalf("pin %s (%s): %v", envKey, ref, err)
		}
		return envKey + "=" + res.SourceReference
	}
	env := []string{pin("FAAS_DEPLOY_BASE_REF_MINIMAL", imaged.BaseRefMinimal)}
	for _, row := range imaged.DefaultRuntimeBaseRefs {
		if row.EnvOverride != "" {
			env = append(env, pin(row.EnvOverride, row.Ref))
		}
	}
	return env
}
