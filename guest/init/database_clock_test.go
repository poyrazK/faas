package main

import (
	"testing"
	"time"
)

// adr: 1027 — a database VM follows its host's clock, and never turns a
// running database's time back.
func TestPlanClockCorrection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		behind  time.Duration
		running bool
		want    clockCorrection
	}{
		{"boot behind", 176 * time.Millisecond, false, clockCorrection{step: 176 * time.Millisecond}},
		{"boot ahead", -2 * time.Second, false, clockCorrection{step: -2 * time.Second}},
		{"boot aligned", 20 * time.Microsecond, false, clockCorrection{}},
		{"running drifted behind", 300 * time.Microsecond, true, clockCorrection{slew: 300 * time.Microsecond}},
		{"running drifted ahead", -300 * time.Microsecond, true, clockCorrection{slew: -300 * time.Microsecond}},
		{"running far behind", 3 * time.Second, true, clockCorrection{step: 3 * time.Second}},
		{"running far ahead", -3 * time.Second, true, clockCorrection{slew: -databaseClockMaxSlew}},
		{"running aligned", -20 * time.Microsecond, true, clockCorrection{}},
	} {
		if got := planClockCorrection(tc.behind, tc.running); got != tc.want {
			t.Errorf("%s: planClockCorrection(%v, %v) = %+v, want %+v", tc.name, tc.behind, tc.running, got, tc.want)
		}
	}
}
