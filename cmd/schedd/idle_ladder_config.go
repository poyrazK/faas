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
}

// quietPauseSetter applies the quiet pause delay (sched.Engine).
type quietPauseSetter interface {
	SetQuietPauseAfterMillis(ms int) error
}

// idleLadderSwitches holds the idle ladder's hot schedd settings.
type idleLadderSwitches struct {
	idleOut    *runtimeconfig.BoolFlag
	cronWake   *runtimeconfig.BoolFlag
	quietPause quietPauseSetter
}

// applyIdleLadderConfig applies one idle ladder key; handled is false for
// any other key.
func applyIdleLadderConfig(s idleLadderSwitches, key string, value json.RawMessage) (handled bool, err error) {
	switch key {
	case runtimeconfig.KeyIdleLadderIdleOut, runtimeconfig.KeyCronPrewake:
		enabled, err := runtimeconfig.Bool(value)
		if err != nil {
			return true, fmt.Errorf("%s must be a boolean: %w", key, err)
		}
		if key == runtimeconfig.KeyIdleLadderIdleOut {
			s.idleOut.Store(enabled)
		} else {
			s.cronWake.Store(enabled)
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
