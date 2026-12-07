package apidserver

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type cacheReadinessTestStore api.CacheStagingProgress

func (s cacheReadinessTestStore) ReadCacheStagingProgress(context.Context, string, string, string, bool) (api.CacheStagingProgress, error) {
	return api.CacheStagingProgress(s), nil
}

func TestCacheStageWaitRequiresEveryGateway(t *testing.T) {
	if problem := waitForCacheStaging(t.Context(), cacheReadinessTestStore{
		Prepared: true, ReadyGateways: 2, ServingGateways: 2,
	}, "app", "candidate", "stage"); problem != nil {
		t.Fatalf("fully staged promotion was refused: %+v", problem)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if problem := waitForCacheStaging(ctx, cacheReadinessTestStore{
		Prepared: true, ReadyGateways: 1, ServingGateways: 2,
	}, "app", "candidate", "stage"); problem == nil || problem.Code != "cache_prepared_promotion_blocked" ||
		!strings.Contains(problem.Detail, "1 of 2") {
		t.Fatalf("missing or unclear readiness refusal: %+v", problem)
	}
}
