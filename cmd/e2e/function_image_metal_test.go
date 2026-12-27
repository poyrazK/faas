//go:build metal

package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261225170000: the packages and files a function's image declares are
// in the running function, not only in the builder's output. Each handler runs
// jq and reads a file its build command wrote, on a Debian base (node24) and a
// Wolfi one (python313), after a restore and again from a rebuild whose image
// step comes from the build cache. The handlers are the journey's.
func TestFunctionImageMetal(t *testing.T) {
	if !metalAvailable(t) {
		return
	}
	if os.Getenv("FAAS_BUILDER_BASE_PATH") == "" {
		t.Skip("FAAS_BUILDER_BASE_PATH unset; skipping metal function image test")
	}
	// A function pins its runtime release, which needs a base ref with a digest.
	env := append(append(secretSealingEnv(t), pinnedRuntimeBaseEnv(t)...),
		"FAAS_FUNCTION_RUNNER_NODE24="+realFunctionRunner(t, "node24"),
		"FAAS_FUNCTION_RUNNER_PYTHON313="+realFunctionRunner(t, "python313"))
	pool := pgtest.OpenMigrated(t)
	if pool == nil {
		return
	}
	if err := dbMigrateUp(t, pool); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_E2E_API_HOSTING_SMOKE", "1")
	h := e2etest.Start(t, pool, e2etest.All, env...)
	t.Cleanup(func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	})
	key := h.SeedAccount(t.Context(), api.PlanPro)
	store := state.NewPgStore(pool)
	image := &api.FunctionImage{Packages: []string{"jq"}, Run: []string{`printf 'built %s' "it's here" > /opt/journey-marker`}}

	for _, tc := range []struct{ runtime, fixture, handler string }{
		{"node24", "function-image/node", "handler.handler"},
		{"python313", "function-image/python", "handler.handler"},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			slug := "fn-image-" + tc.runtime + "-" + randHexSuffix()
			public := false
			if got := postOK(t, h, key, "/v1/apps", api.CreateAppRequest{Slug: slug, Type: "function", Runtime: tc.runtime, RequireAuthn: &public}); got != http.StatusCreated {
				t.Fatalf("create function: status=%d", got)
			}
			appID := mustGetAppID(t, h, key, slug)
			// `gregale deploy` sends the handler's image this way before it uploads.
			// Pro defaults to bearer public auth (ADR-079); the GETs are anonymous.
			if body, status := doReq(t, h, key, http.MethodPatch, "/v1/apps/"+slug, map[string]any{
				"function_image": image, "public_auth": map[string]any{"mode": "open"},
			}); status != http.StatusOK {
				t.Fatalf("set function_image: status=%d body=%s", status, body)
			}
			for _, round := range []string{"first build", "cached rebuild"} {
				raw, status := postBinaryFunctionDeployment(t, h, key, slug, journeyFixture(t, tc.fixture), tc.runtime, tc.handler)
				if status != http.StatusAccepted {
					t.Fatalf("%s: status=%d body=%s", round, status, raw)
				}
				depID, _ := parseQueuedDeployment(t, raw)
				ctx, cancel := context.WithTimeout(t.Context(), sourceDeployCtxTimeout())
				defer cancel()
				dep, _, err := e2etest.WaitForSourceDeployment(ctx, t, pool, depID, sharedBaseStallWindow, sharedBaseCeiling)
				if err != nil {
					t.Fatalf("%s did not go live: %v", round, err)
				}
				t.Logf("%s: runtime_base=%q app layer=%d bytes", round, dep.RuntimeBase, dep.RootfsBytes)
				if _, err := e2etest.WaitForAppParked(ctx, t, pool, appID, 90*time.Second); err != nil {
					t.Fatalf("%s: prime did not park: %v", round, err)
				}
				waitAfterRestoreSnapshot(t, store, depID, "")

				body, wakeID, code := doGetWithHostCapturingWakeID(t, h.HTTPClient(), gatewayAppURL(h, slug), slug+".apps.test.example", 60*time.Second)
				var got struct{ JQ, Marker string }
				if code != http.StatusOK || json.Unmarshal(body, &got) != nil || got.JQ != "3" || got.Marker != "built it's here" {
					t.Fatalf("%s: GET status=%d body=%q, want jq's 3 and the build command's file", round, code, body)
				}
				if _, err := e2etest.WaitForWakeMethod(ctx, t, pool, wakeID, "restore", 10*time.Second); err != nil {
					t.Fatalf("%s: %v", round, err)
				}
			}
		})
	}
}

// realFunctionRunner returns FAAS_E2E_FUNCTION_RUNNER_<RUNTIME>, or builds
// that runtime's runner from this tree; the harness stages placeholders.
func realFunctionRunner(t *testing.T, runtime string) string {
	t.Helper()
	if path := os.Getenv("FAAS_E2E_FUNCTION_RUNNER_" + strings.ToUpper(runtime)); path != "" {
		return path
	}
	path := filepath.Join(t.TempDir(), runtime+"-runner")
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", path, "./guest/runners/"+runtime)
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the %s runner: %v\n%s", runtime, err, out)
	}
	return path
}
