package main

import "time"

// A database VM has no network, so no NTP: it takes the time from its host
// through KVM's PTP clock (ADR-1027). PostgreSQL stamps every commit with the
// guest's clock and a restore names a point in real time, so an offset moves
// the restore's cut by that much.

const (
	// databaseClockInterval is how often a running guest compares clocks.
	databaseClockInterval = 30 * time.Second
	// databaseClockTolerance is the offset left alone: about what reading
	// both clocks costs.
	databaseClockTolerance = 50 * time.Microsecond
	// databaseClockMaxSlew is the most one adjtime call takes.
	databaseClockMaxSlew = 500 * time.Millisecond
)

// clockCorrection is how to remove an offset between the host's clock and
// the guest's: at most one of its fields is set.
type clockCorrection struct {
	step time.Duration
	slew time.Duration
}

// planClockCorrection decides how a guest whose clock trails the host's by
// behind (negative when it leads) catches up. Before PostgreSQL runs it steps
// either way. Afterwards time never goes backwards: a small offset is slewed,
// a large lag is stepped over, and a large lead is slewed off bit by bit.
func planClockCorrection(behind time.Duration, running bool) clockCorrection {
	switch {
	case behind.Abs() <= databaseClockTolerance:
		return clockCorrection{}
	case !running, behind > databaseClockMaxSlew:
		return clockCorrection{step: behind}
	default:
		return clockCorrection{slew: max(behind, -databaseClockMaxSlew)}
	}
}
