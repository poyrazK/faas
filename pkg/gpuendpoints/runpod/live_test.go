package runpod

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/gpuendpoints/providertest"
)

// TestRunpodLive runs the qualification kit on a real account. It costs GPU
// time, so it runs only when an operator sets every variable below. The image
// must be pinned by digest and answer 200 on /healthz, port 8080.
func TestRunpodLive(t *testing.T) {
	image, centers := os.Getenv("GPU_LIVE_IMAGE"), os.Getenv("GPU_LIVE_DATA_CENTERS")
	if image == "" || centers == "" || os.Getenv("GPU_LIVE_API_KEY") == "" || os.Getenv("GPU_LIVE_REQUEST_KEY") == "" {
		t.Skip("set GPU_LIVE_IMAGE, GPU_LIVE_DATA_CENTERS, GPU_LIVE_API_KEY and GPU_LIVE_REQUEST_KEY to spend money on a real check")
	}
	provider, err := New(gpu.BackendConfig{ID: "live", Driver: "runpod", Region: "live", Namespace: "gregale-qualification",
		Settings:  map[string]string{"data-centers": centers, "max-workers": "1"},
		SecretEnv: map[string]string{"api-key": "GPU_LIVE_API_KEY", "request-key": "GPU_LIVE_REQUEST_KEY"}}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	spec := testSpec()
	spec.Image, spec.MaxWorkers, spec.GPUClass = image, 1, gpu.GPU16GB
	report, err := providertest.Check(context.Background(), provider, providertest.Options{
		Spec: spec, Ready: 15 * time.Minute, Stop: 2 * time.Minute, Usage: 15 * time.Minute, Poll: 10 * time.Second,
		Client: &http.Client{Timeout: 3 * time.Minute}, Sleep: time.Sleep, Now: time.Now,
	})
	t.Logf("cold start %s, stop %s, usage final after %s, %d GPU ms", report.ColdStart, report.Stop, report.UsageDelay, report.Usage.GPUMilliseconds)
	if err != nil {
		t.Fatal(err)
	}
}
