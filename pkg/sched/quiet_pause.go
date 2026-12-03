package sched

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// quietPauseAfterMS is the ADR-1151 quiet pause delay schedd asks vmmd for.
// It applies to apps whose declared pause is between_requests, the default
// for functions: their contract is request-driven, as on AWS Lambda, so
// pausing between requests changes the least for them. Any other app opts
// in by declaring it. vmmd applies quiet pause only where its own
// quiet_pause switch is on.
func quietPauseAfterMS(app state.App, mode string, privateNetworkID string) int64 {
	if !pauseTierWorkload(app, mode, privateNetworkID) {
		return 0
	}
	if api.EffectivePause(app.Manifest.Pause, app.Type == state.AppTypeFunction) != api.PauseBetweenRequests {
		return 0
	}
	return api.QuietPauseAfterMillis
}

// SetQuietPauseAfterMillis applies runtime config quiet_pause_after_ms
// (ADR-20261107122928 amendment 6): the quiet pause delay schedd asks vmmd
// for on the instances quietPauseAfterMS pauses, from their next wake. 0
// restores api.QuietPauseAfterMillis.
func (e *Engine) SetQuietPauseAfterMillis(ms int) error {
	if ms != 0 && !api.ValidQuietPauseAfterMillis(ms) {
		return fmt.Errorf("quiet pause delay %d ms: must be between %d and %d", ms, api.QuietPauseAfterMillisMin, api.QuietPauseAfterMillis)
	}
	e.quietPauseAfterMS.Store(int64(ms))
	return nil
}

// quietPauseAfterMSFor is quietPauseAfterMS with the engine's
// quiet_pause_after_ms override applied.
func (e *Engine) quietPauseAfterMSFor(app state.App, mode string, privateNetworkID string) int64 {
	after := quietPauseAfterMS(app, mode, privateNetworkID)
	if after <= 0 {
		return after
	}
	if ms := e.quietPauseAfterMS.Load(); ms > 0 {
		return ms
	}
	return after
}

// idleLadderGuardedPause reports whether vmmd may quiet-pause an instance
// between requests behind the idle ladder's activity guard
// (ADR-20261107122928 §6): a request-serving app that declared no pause and
// is not a function (functions quiet-pause already). An app that declared
// when_idle or never keeps what it declared. vmmd applies it only where its
// idle_ladder_apps switch is on.
func idleLadderGuardedPause(app state.App, mode, privateNetworkID string) bool {
	return pauseTierWorkload(app, mode, privateNetworkID) &&
		app.Type != state.AppTypeFunction && app.Manifest.Pause == ""
}

// pauseTierWorkload reports whether the pause tiers may pause an instance
// at all (ADR-1151): a request-serving workload woken as an ordinary
// instance. Workers, services, jobs and mirror instances keep running, and
// private-network peers stay awake because their traffic bypasses vmmd's
// forward path.
func pauseTierWorkload(app state.App, mode, privateNetworkID string) bool {
	if privateNetworkID != "" {
		return false
	}
	switch app.WorkloadClass {
	case "", state.WorkloadClassHTTP, state.WorkloadClassGraphQL, state.WorkloadClassGRPC:
	default:
		return false
	}
	return mode == "" || mode == string(state.InstanceModeNormal)
}
