package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261112121456 amendment 2: a sandbox VM has no instances row, so the
// ADR-361 recycle cannot find it. Its session is stopped instead, and the
// stop counts toward the same account abuse hold.

// sandboxAbuseMetricApp is the app label of a sandbox stop on
// schedd_egress_abuse_recycles_total, so FaasTenantEgressAbuse pages for it.
const sandboxAbuseMetricApp = "sandbox"

// SandboxAbuseStore stops one sandbox session; *agentstore.Store implements
// it. stopped is false when the session is not running or was asked to stop
// within repeat.
type SandboxAbuseStore interface {
	StopSandboxForAbuse(ctx context.Context, sandboxID, code, message string, repeat time.Duration) (accountID string, stopped bool, err error)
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
	accountID, stopped, err := sandboxes.StopSandboxForAbuse(ctx, sandboxID, "egress_"+string(reason),
		sandboxAbuseMessage(reason, observed, limit), api.SandboxEgressAbuseRepeatSeconds*time.Second)
	if err != nil {
		return fmt.Errorf("sched: sandbox egress abuse: %w", err)
	}
	if !stopped {
		return nil
	}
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
	reached, err := e.noteAbuseStrike(ctx, accountID, reason.holdReason(), "")
	if err != nil || !reached {
		return err
	}
	detail["recycles"], detail["window_seconds"] = api.EgressFanoutHoldRecycles, api.EgressFanoutHoldWindowSeconds
	return e.HoldAccountForAbuse(ctx, accountID, reason.holdReason(), detail)
}

// sandboxAbuseMessage is the outcome message the session's owner sees.
func sandboxAbuseMessage(reason EgressAbuseReason, observed, limit int64) string {
	if reason == EgressAbuseFlood {
		return fmt.Sprintf("the sandbox flooded a destination: %d new connections were dropped in a minute and the plan's limit is %d", observed, limit)
	}
	return fmt.Sprintf("the sandbox connected to %d new addresses in a minute and the plan's limit is %d", observed, limit)
}
