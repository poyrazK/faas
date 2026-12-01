package gateway_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
)

type boundPreviewRouter struct {
	deny  error
	reads int
}

func (r *boundPreviewRouter) ResolveHost(context.Context, string) (gateway.App, bool, error) {
	r.reads++
	return gateway.App{ID: "preview", IsPreview: true}, true, nil
}

func (r *boundPreviewRouter) CheckSupabasePreviewRoute(context.Context, gateway.App) error {
	return r.deny
}

func TestSupabasePreviewGuardChecksCachedPublicRoute(t *testing.T) {
	router := &boundPreviewRouter{}
	backend := gateway.NewPGBackend(router, gateway.NewFakeScheduler(""), nil)
	const host = "pr-42-demo.example.test"
	if _, found, err := backend.LookupHostPolicy(t.Context(), host); !found || err != nil {
		t.Fatalf("first route was not allowed: %v %v", found, err)
	}
	router.deny = errors.New("production project changed")
	if _, found, err := backend.LookupHostPolicy(t.Context(), host); found || !errors.Is(err, router.deny) {
		t.Fatalf("cached route served stale preview: %v %v", found, err)
	}
	if router.reads != 1 {
		t.Fatalf("expected the cached host path, got %d reads", router.reads)
	}
}
