//go:build metal

// auth_template_free_layer_metal_test.go — ADR-20261206194000 amendments 2
// and 3: the Gregale Auth template, built by the real builder
// FROM ${GREGALE_RUNNER_NODE24}, keeps its app layer above the node24 runner
// base and within 256 MB, the tightest plan's app layer limit. Auth itself runs
// on Hobby and above; the Free-plan app is only the strictest layer cap, a
// guard that the template stays on the runner base (314 MB without it).
//
// The app is an ordinary app with no Auth database, so it is not expected to
// serve: the test stops once imaged has stamped the layer (or the deployment
// failed first, which fails the test with imaged's reason).
package e2e_test

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// authTemplateSource is the Auth template as `gregale auth create` uploads
// it, without node_modules, the Node tests and the Procfile. The Procfile only
// adds the migration release command, which this harness does not enable; the
// image and its layer are the Dockerfile's either way.
func authTemplateSource(t *testing.T) []byte {
	t.Helper()
	root := filepath.Join("..", "gregale", "templates", "auth")
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if rel == "node_modules" || rel == "test" {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "Procfile" {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(body)
		return nil
	})
	if err != nil {
		t.Fatalf("read Auth template: %v", err)
	}
	if !strings.Contains(files["Dockerfile"], "FROM ${GREGALE_RUNNER_NODE24}") {
		t.Fatal("Auth template no longer builds on the node24 runner base")
	}
	files["faas-build-token"] = time.Now().UTC().Format(time.RFC3339Nano) + "\n"
	return buildTarGz(t, files)
}

func TestAuthTemplateFitsFreeLayerMetal(t *testing.T) {
	host := newSharedRuntimeApp(t, "authfreehost", "auth free layer host")
	if host == nil {
		return
	}
	app := addSharedRuntimeApp(t, host.h, host.pool, api.PlanFree, "authfree")
	limits, _ := api.LimitsFor(api.PlanFree)
	maxBytes := int64(limits.AppLayerMaxMB) << 20

	raw, status := postMultipartDeployment(t, app.h, app.key, app.slug, authTemplateSource(t), true, "dddddddd-0000-4000-8000-000000000001")
	if status != http.StatusAccepted {
		t.Fatalf("deploy: status=%d body=%s", status, raw)
	}
	depID, _ := parseQueuedDeployment(t, raw)
	ctx, cancel := context.WithTimeout(context.Background(), sharedBaseCeiling+5*time.Minute)
	defer cancel()
	var dep state.Deployment
	for {
		got, err := app.store.DeploymentByID(ctx, depID)
		if err != nil {
			t.Fatalf("read deployment %s: %v", depID, err)
		}
		dep = got
		// Build completion first records the builder's OCI export in the
		// rootfs columns; imaged then replaces them with the app layer.
		if dep.RootfsKey == storagekey.AppLayer(app.slug, depID) && dep.RootfsBytes > 0 {
			break
		}
		if dep.Status == state.DeployFailed {
			t.Fatalf("Auth template deployment failed before its layer was stamped: %s (%s)", dep.Error, dep.ErrorCode)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Auth template layer not stamped within %s (status %q)", sharedBaseCeiling, dep.Status)
		case <-time.After(5 * time.Second):
		}
	}
	t.Logf("Auth template app layer: %d bytes (%.1f MB), runtime_base %q", dep.RootfsBytes, float64(dep.RootfsBytes)/(1<<20), dep.RuntimeBase)
	if dep.RuntimeBase != "node24" {
		t.Fatalf("deployment runtime_base = %q, want node24", dep.RuntimeBase)
	}
	if dep.RootfsBytes > maxBytes {
		t.Fatalf("Auth template app layer = %d bytes, above Free's %d MB app layer limit", dep.RootfsBytes, limits.AppLayerMaxMB)
	}
}
