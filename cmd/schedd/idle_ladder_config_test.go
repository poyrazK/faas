// adr: 20261107122928 — amendment 6: schedd applies the idle ladder's hot
// switches from runtime config and refuses malformed values.
package main

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/runtimeconfig"
)

type fakeQuietPause struct {
	ms  int
	err error
}

func (f *fakeQuietPause) SetQuietPauseAfterMillis(ms int) error {
	if f.err != nil {
		return f.err
	}
	f.ms = ms
	return nil
}

func TestApplyIdleLadderConfig(t *testing.T) {
	pause := &fakeQuietPause{}
	s := idleLadderSwitches{
		idleOut:       runtimeconfig.NewBoolFlag(false),
		cronWake:      runtimeconfig.NewBoolFlag(true),
		inboundOnly:   runtimeconfig.NewBoolFlag(false),
		quietPause:    pause,
		idleOutWired:  true,
		cronWakeWired: true,
	}
	for _, tc := range []struct {
		key, value string
	}{
		{runtimeconfig.KeyIdleLadderIdleOut, "true"},
		{runtimeconfig.KeyCronPrewake, "false"},
		{runtimeconfig.KeyQuietPauseAfterMillis, "250"},
		{runtimeconfig.KeyIdleInboundFlowsOnly, "true"},
	} {
		handled, err := applyIdleLadderConfig(s, tc.key, json.RawMessage(tc.value))
		if !handled || err != nil {
			t.Fatalf("%s=%s: handled %v err %v", tc.key, tc.value, handled, err)
		}
	}
	if !s.inboundOnly.Load() {
		t.Fatal("inbound-only switch not applied")
	}
	if !s.idleOut.Load() || s.cronWake.Load() || pause.ms != 250 {
		t.Fatalf("idle-out %v cron pre-wake %v pause %d, want true false 250", s.idleOut.Load(), s.cronWake.Load(), pause.ms)
	}

	for _, tc := range []struct {
		key, value string
	}{
		{runtimeconfig.KeyIdleLadderIdleOut, `"yes"`},
		{runtimeconfig.KeyQuietPauseAfterMillis, `"fast"`},
		{runtimeconfig.KeyIdleInboundFlowsOnly, `"on"`},
	} {
		if handled, err := applyIdleLadderConfig(s, tc.key, json.RawMessage(tc.value)); !handled || err == nil {
			t.Fatalf("%s=%s: handled %v err %v, want handled with an error", tc.key, tc.value, handled, err)
		}
	}
	pause.err = errors.New("out of range")
	if _, err := applyIdleLadderConfig(s, runtimeconfig.KeyQuietPauseAfterMillis, json.RawMessage("1")); err == nil {
		t.Fatal("engine refusal not returned")
	}
	if handled, _ := applyIdleLadderConfig(s, runtimeconfig.KeyDevPrimeServes, json.RawMessage("true")); handled {
		t.Fatal("unrelated key handled")
	}
}

// A switch turned on where its prerequisite is missing fails, so its apply
// receipt does not claim it took effect; turning it off still succeeds.
func TestApplyIdleLadderConfigNeedsPrerequisite(t *testing.T) {
	s := idleLadderSwitches{
		idleOut:  runtimeconfig.NewBoolFlag(false),
		cronWake: runtimeconfig.NewBoolFlag(false),
	}
	for _, key := range []string{runtimeconfig.KeyIdleLadderIdleOut, runtimeconfig.KeyCronPrewake} {
		if _, err := applyIdleLadderConfig(s, key, json.RawMessage("true")); err == nil {
			t.Fatalf("%s=true without its prerequisite: want an error", key)
		}
		if _, err := applyIdleLadderConfig(s, key, json.RawMessage("false")); err != nil {
			t.Fatalf("%s=false without its prerequisite: %v", key, err)
		}
	}
}
