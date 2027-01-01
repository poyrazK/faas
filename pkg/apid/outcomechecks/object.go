package outcomechecks

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Objects reads what a check asks about one object.
type Objects struct {
	// Find returns nil when the app's bucket holds no such object, and
	// state.ErrNotFound when the app has no such bucket.
	Find func(ctx context.Context, accountID, appID, bucket, key string) (*outcomecheck.Object, error)
}

func (o *Objects) try(ctx context.Context, a attempt, check api.AgentOutcomeObjectCheck) (agentstore.OutcomeCheckVerdict, string) {
	if len(a.c.Params) == 0 {
		return a.unavailable("the check's key was lost")
	}
	found, err := o.Find(ctx, a.c.AccountID, a.c.AppID, check.Bucket, a.c.Params[0])
	if errors.Is(err, state.ErrNotFound) {
		return a.refused(api.AgentOutcomeCodeBucketNotFound, fmt.Sprintf("the agent's app has no production bucket named %q", check.Bucket))
	}
	if err != nil {
		return a.unavailable("the bucket could not be read")
	}
	return a.judged(outcomecheck.EvaluateObject(check, a.c.Params, found))
}
