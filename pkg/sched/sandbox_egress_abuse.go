package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ADR-20261112121456 amendment 2: a sandbox VM has no instances row, so the
// ADR-361 recycle cannot find it. Its session is stopped instead, and the
// stop counts toward the same account abuse hold.

// sandboxAbuseMetricApp is the app label of a sandbox stop on
// schedd_egress_abuse_recycles_total, so FaasTenantEgressAbuse pages for it.
const sandboxAbuseMetricApp = "sandbox"

// SandboxAbuseStore stops one sandbox session and records its account's
// strike and hold with it, so an error leaves nothing half done;
// *agentstore.Store implements it.
type SandboxAbuseStore interface {
	StopSandboxForAbuse(ctx context.Context, sandboxID string, abuse agentstore.SandboxAbuse) (agentstore.SandboxAbuseStop, error)
}

// SandboxIDOfInstance is the session whose VM instanceID names, the inverse
// of SandboxInstanceID.
func SandboxIDOfInstance(instanceID string) (string, bool) {
	id, ok := strings.CutPrefix(instanceID, SandboxInstanceID(""))
	return id, ok && id != ""
}

// StopSandboxForEgressAbuse stops the session of a sandbox VM that reached an
// egress abuse ceiling and records a strike against its account, which places
// the account abuse hold on the api.EgressFanoutHoldRecycles-th one within the
// window. A signal already acted on is ignored.
func (e *Engine) StopSandboxForEgressAbuse(ctx context.Context, sandboxes SandboxAbuseStore, instanceID string, reason EgressAbuseReason, observed, limit int64) error {
	sandboxID, ok := SandboxIDOfInstance(instanceID)
	if !ok {
		return fmt.Errorf("sched: sandbox egress abuse: %q is not a sandbox VM", instanceID)
	}
	stop, err := sandboxes.StopSandboxForAbuse(ctx, sandboxID, agentstore.SandboxAbuse{
		Code: "egress_" + string(reason), Message: sandboxAbuseMessage(reason, observed, limit),
		Repeat: api.SandboxEgressAbuseRepeatSeconds * time.Second, HoldReason: reason.holdReason(),
		HoldStrikes: api.EgressFanoutHoldRecycles, Window: abuseHoldWindow(),
	})
	if err != nil {
		// The store may have stopped the session before it failed.
		err = fmt.Errorf("sched: sandbox egress abuse: %w", err)
	}
	if !stop.Stopped {
		return err
	}
	accountID := stop.AccountID
	e.log.Warn("egress abuse: stopped sandbox", "sandbox", sandboxID, "account", accountID,
		"signal", reason, "observed_per_min", observed, "limit", limit)
	if e.ops != nil {
		e.ops.EgressAbuseRecycled(sandboxAbuseMetricApp, string(reason)).Inc()
	}
	detail := map[string]any{"sandbox": sandboxID, "signal": string(reason), "observed_per_min": observed, "limit": limit}
	if data, marshalErr := json.Marshal(detail); marshalErr == nil {
		if auditErr := e.store.AppendEvent(ctx, "schedd", "sandbox.egress_abuse", &accountID, data); auditErr != nil {
			e.log.Warn("sandbox egress abuse: audit write failed", "sandbox", sandboxID, "err", auditErr)
		}
	}
	if !stop.Held {
		return err
	}
	detail["recycles"], detail["window_seconds"] = api.EgressFanoutHoldRecycles, api.EgressFanoutHoldWindowSeconds
	return errors.Join(err, e.accountHeld(ctx, accountID, reason.holdReason(), e.clock(), detail))
}

// sandboxAbuseMessage is the outcome message the session's owner sees.
func sandboxAbuseMessage(reason EgressAbuseReason, observed, limit int64) string {
	if reason == EgressAbuseFlood {
		return fmt.Sprintf("the sandbox flooded a destination: %d new connections were dropped in a minute and the plan's limit is %d", observed, limit)
	}
	return fmt.Sprintf("the sandbox connected to %d new addresses in a minute and the plan's limit is %d", observed, limit)
}
