package main

// ADR-20261107122928 amendment 6: the idle ladder's schedd switches are hot
// runtime config. FAAS_IDLE_LADDER_IDLE_OUT and FAAS_CRON_PREWAKE stay the
// values a schedd starts with; an applied row overrides them until the next
// row.

import (
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/runtimeconfig"
)

// idleLadderConfigKeys are the runtime config keys applyIdleLadderConfig
// handles.
var idleLadderConfigKeys = []string{
	runtimeconfig.KeyIdleLadderIdleOut,
	runtimeconfig.KeyCronPrewake,
	runtimeconfig.KeyQuietPauseAfterMillis,
	runtimeconfig.KeyIdleInboundFlowsOnly,
}

// quietPauseSetter applies the quiet pause delay (sched.Engine).
type quietPauseSetter interface {
	SetQuietPauseAfterMillis(ms int) error
}

// idleLadderSwitches holds the idle ladder's hot schedd settings.
type idleLadderSwitches struct {
	idleOut  *runtimeconfig.BoolFlag
	cronWake *runtimeconfig.BoolFlag
	// inboundOnly is G7's inbound-only switch (amendment 10). It needs no
	// prerequisite: a node that does not split flows keeps the total.
	inboundOnly *runtimeconfig.BoolFlag
	quietPause  quietPauseSetter
	// idleOutWired and cronWakeWired report whether this schedd has the
	// switch's restart-bound prerequisite: the quiet pause ledger for
	// idle-out, the prewarm drain for cron pre-wake. Without it the switch
	// is not wired and turning it on would do nothing.
	idleOutWired  bool
	cronWakeWired bool
}

// applyIdleLadderConfig applies one idle ladder key; handled is false for
// any other key. Turning a switch on where its prerequisite is missing is
// an error, so the apply receipt shows it failed rather than applied.
func applyIdleLadderConfig(s idleLadderSwitches, key string, value json.RawMessage) (handled bool, err error) {
	switch key {
	case runtimeconfig.KeyIdleLadderIdleOut, runtimeconfig.KeyCronPrewake:
		enabled, err := runtimeconfig.Bool(value)
		if err != nil {
			return true, fmt.Errorf("%s must be a boolean: %w", key, err)
		}
		if key == runtimeconfig.KeyIdleLadderIdleOut {
			s.idleOut.Store(enabled)
			if enabled && !s.idleOutWired {
				return true, fmt.Errorf("%s has no effect on this schedd: it needs quiet_pause_ledger (FAAS_QUIET_PAUSE_LEDGER)", key)
			}
		} else {
			s.cronWake.Store(enabled)
			if enabled && !s.cronWakeWired {
				return true, fmt.Errorf("%s has no effect on this schedd: it needs the prewarm drain (FAAS_PREWARM_ENABLED=1)", key)
			}
		}
		return true, nil
	case runtimeconfig.KeyIdleInboundFlowsOnly:
		enabled, err := runtimeconfig.Bool(value)
		if err != nil {
			return true, fmt.Errorf("%s must be a boolean: %w", key, err)
		}
		if s.inboundOnly != nil {
			s.inboundOnly.Store(enabled)
		}
		return true, nil
	case runtimeconfig.KeyQuietPauseAfterMillis:
		ms, err := runtimeconfig.Int(value)
		if err != nil {
			return true, fmt.Errorf("%s must be an integer: %w", key, err)
		}
		if s.quietPause == nil {
			return true, nil
		}
		return true, s.quietPause.SetQuietPauseAfterMillis(ms)
	}
	return false, nil
}
