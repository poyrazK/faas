// adr: 20261223120000
package apidserver_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/outboundai"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// writeCounter counts the canary writes that reach the store.
type writeCounter struct {
	outboundai.RolloutStore
	launches, decisions int
}

func (c *writeCounter) Launch(_ context.Context, _, _ string, config aitasks.RolloutConfig) (aitasks.Rollout, error) {
	c.launches++
	return aitasks.Rollout{ID: uuid.NewString(), Config: config}, nil
}

func (c *writeCounter) Decide(_ context.Context, k aitasks.Scope, _ aitasks.Decision) (aitasks.Rollout, error) {
	c.decisions++
	return aitasks.Rollout{ID: k.ID}, nil
}

// A launch or decision whose response was lost is retried with its key and
// answers the first result; it does not run twice.
func TestAITaskCanaryWritesReplay(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.CreateApp(t, e, "ai-canary-replay")
	on := platformflags.Definition{Enabled: true, Default: true}
	if _, err := (*e.S()).ApplyRuntimeConfig(platformflags.ConfigKey(platformflags.AIGateway), on.Marshal(), 1); err != nil {
		t.Fatal(err)
	}
	store := &writeCounter{}
	(*e.S()).SetAIRolloutsForTest(store)
	base := "/v1/apps/" + app.Slug + "/ai-rollouts"
	for path, body := range map[string]any{
		base: map[string]any{"task_type": "support", "success_rule": "resolved", "control_route": uuid.NewString(), "candidate_route": uuid.NewString(),
			"deployment_id": uuid.NewString(), "prompt_id": uuid.NewString(), "prompt_version": 1, "enrollment_minutes": 60,
			"min_completion_percent": 80, "min_quality_percent": 80, "max_p95_ms": 10000, "deadline_minutes": 60},
		base + "/" + uuid.NewString() + "/decision": map[string]any{"action": "promote", "revision": 7},
	} {
		key := map[string]string{"Idempotency-Key": uuid.NewString()}
		first := e.Do(t, http.MethodPost, path, body, key)
		retry := e.Do(t, http.MethodPost, path, body, key)
		if first.Code > 299 || retry.Code != first.Code || retry.Header().Get("Idempotent-Replayed") != "true" || retry.Body.String() != first.Body.String() {
			t.Errorf("%s = %d %s, retry = %d %s", path, first.Code, first.Body, retry.Code, retry.Body)
		}
	}
	if store.launches != 1 || store.decisions != 1 {
		t.Errorf("%d launches and %d decisions ran, want one each", store.launches, store.decisions)
	}
}
