package providertest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
)

// reference is the smallest adapter that keeps every promise. Each fault
// breaks one of them.
type reference struct {
	fault     string
	now       time.Time
	url       string
	resource  string
	made      int
	suspended bool
	gone      bool
	created   time.Time
	stopped   time.Time
}

func (r *reference) Capabilities() gpu.Capabilities {
	return gpu.Capabilities{GPUClasses: []gpu.GPUClass{gpu.GPU24GB}, MaxWorkers: 1, HTTPIngress: true, UsageAfterDelete: true, MaxRequestTimeoutSeconds: 600}
}

func (r *reference) Apply(_ context.Context, request gpu.ApplyRequest) (gpu.Observation, error) {
	if request.ResourceID != "" && r.gone && r.fault != "deleted looks alive" {
		return gpu.Observation{}, gpu.ErrGone
	}
	if r.resource == "" || r.fault == "duplicate create" && request.ResourceID == "" {
		r.made++
		r.resource, r.created = "res-"+strconv.Itoa(r.made), r.now
	}
	r.suspended = request.Suspended
	return gpu.Observation{ResourceID: r.resource, Status: gpu.ProviderReady, Generation: request.Generation}, nil
}

func (r *reference) Delete(_ context.Context, request gpu.DeleteRequest) (gpu.DeleteResult, error) {
	if r.fault == "delete needs the ID" && request.ResourceID == "" {
		return gpu.DeleteResult{}, nil
	}
	if !r.gone {
		r.gone, r.stopped = true, r.now
	}
	return gpu.DeleteResult{Gone: true}, nil
}

func (r *reference) Usage(context.Context, gpu.UsageRequest) (gpu.Usage, error) {
	usage := gpu.Usage{GPUMilliseconds: r.stopped.Sub(r.created).Milliseconds(), CompleteThrough: r.now}
	switch r.fault {
	case "usage never final":
		usage.CompleteThrough = r.created
	case "usage lost":
		usage.GPUMilliseconds = 0
	}
	return usage, nil
}

func (r *reference) Target(context.Context, gpu.TargetRequest) (gpu.Target, error) {
	return gpu.Target{URL: r.url, Authorization: "Bearer key"}, nil
}

func (r *reference) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.now = r.now.Add(time.Second)
	switch {
	case request.Header.Get("Authorization") != "Bearer key" && r.fault != "open to anyone":
		w.WriteHeader(http.StatusUnauthorized)
	case r.gone || r.suspended && r.fault != "suspend keeps serving":
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

func TestCheckAcceptsTheReferenceAndFindsEachFault(t *testing.T) {
	for _, fault := range []string{"", "duplicate create", "suspend keeps serving", "delete needs the ID", "deleted looks alive", "usage never final", "usage lost", "open to anyone"} {
		t.Run(fault, func(t *testing.T) {
			provider := &reference{fault: fault, now: time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)}
			server := httptest.NewTLSServer(provider)
			defer server.Close()
			provider.url = server.URL
			_, err := Check(context.Background(), provider, Options{
				Spec: gpu.Spec{
					Region: "us-east", GPUClass: gpu.GPU24GB, Image: "registry.example/echo@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/healthz",
					MaxWorkers: 1, IdleTimeoutSeconds: 60, RequestTimeoutSeconds: 60, MonthlySpendCapMillicents: 1,
				},
				Ready: time.Minute, Stop: time.Minute, Usage: time.Minute, Poll: 10 * time.Second, Client: server.Client(),
				Sleep: func(d time.Duration) { provider.now = provider.now.Add(d) }, Now: func() time.Time { return provider.now },
			})
			if (err != nil) != (fault != "") {
				t.Fatalf("fault %q: %v", fault, err)
			}
		})
	}
}
