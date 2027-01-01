//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// kvmPTPClockName is the name ptp_kvm registers its clock under.
const kvmPTPClockName = "KVM virtual PTP"

// adjOffsetSingleshot is ADJ_OFFSET_SINGLESHOT, adjtime(3)'s slew.
const adjOffsetSingleshot = 0x8001

// hostClock reads the host's wall clock through KVM.
type hostClock struct{ dev *os.File }

func openHostClock() (*hostClock, error) {
	names, err := filepath.Glob("/sys/class/ptp/ptp*/clock_name")
	if err != nil {
		return nil, err
	}
	for _, path := range names {
		name, err := os.ReadFile(path) //nolint:gosec // a fixed sysfs pattern
		if err != nil || strings.TrimSpace(string(name)) != kvmPTPClockName {
			continue
		}
		//nolint:forbidigo // a fixed device name from sysfs, in the guest
		dev, err := os.Open(filepath.Join("/dev", filepath.Base(filepath.Dir(path))))
		if err != nil {
			return nil, err
		}
		return &hostClock{dev: dev}, nil
	}
	return nil, errors.New("the kernel offers no KVM PTP clock")
}

// behind is how far the guest's clock trails the host's. It keeps the
// reading of several that took least, since a VM exit can delay any one.
func (c *hostClock) behind() (time.Duration, error) {
	// FD_TO_CLOCKID: a dynamic POSIX clock is named by its descriptor.
	id := int32(^int(c.dev.Fd())<<3 | 3) //nolint:gosec // a small descriptor
	var offset time.Duration
	best := time.Duration(-1)
	for range 5 {
		var before, host, after unix.Timespec
		if err := unix.ClockGettime(unix.CLOCK_REALTIME, &before); err != nil {
			return 0, err
		}
		if err := unix.ClockGettime(id, &host); err != nil {
			return 0, fmt.Errorf("read the host clock: %w", err)
		}
		if err := unix.ClockGettime(unix.CLOCK_REALTIME, &after); err != nil {
			return 0, err
		}
		took := time.Duration(after.Nano() - before.Nano())
		if best < 0 || took < best {
			best, offset = took, time.Duration(host.Nano()-before.Nano())-took/2
		}
	}
	return offset, nil
}

// align corrects the guest's clock once and reports what it did.
func (c *hostClock) align(running bool) (clockCorrection, error) {
	behind, err := c.behind()
	if err != nil {
		return clockCorrection{}, err
	}
	fix := planClockCorrection(behind, running)
	switch {
	case fix.step != 0:
		var now unix.Timespec
		if err := unix.ClockGettime(unix.CLOCK_REALTIME, &now); err != nil {
			return clockCorrection{}, err
		}
		target := unix.NsecToTimespec(now.Nano() + fix.step.Nanoseconds())
		if err := unix.ClockSettime(unix.CLOCK_REALTIME, &target); err != nil {
			return clockCorrection{}, fmt.Errorf("step the clock: %w", err)
		}
	case fix.slew != 0:
		if _, err := unix.Adjtimex(&unix.Timex{Modes: adjOffsetSingleshot, Offset: fix.slew.Microseconds()}); err != nil {
			return clockCorrection{}, fmt.Errorf("slew the clock: %w", err)
		}
	}
	return fix, nil
}

// alignClock sets the guest's clock from the host's before PostgreSQL runs.
// A host that offers no clock leaves the boot time in place: the database
// still serves, and only the precision of its commit times suffers.
func (g *databaseGuest) alignClock() {
	clock, err := openHostClock()
	if err != nil {
		g.log.Warn("database clock cannot follow the host", "err", err)
		return
	}
	g.clock = clock
	fix, err := clock.align(false)
	if err != nil {
		g.log.Warn("database clock not set from the host", "err", err)
		return
	}
	g.log.Info("database clock set from the host", "step", fix.step)
}

// followHostClock keeps the clock aligned until the guest stops.
func (g *databaseGuest) followHostClock() {
	if g.clock == nil {
		return
	}
	defer func() { _ = g.clock.dev.Close() }()
	ticker := time.NewTicker(databaseClockInterval)
	defer ticker.Stop()
	failing := false
	for {
		select {
		case <-g.done:
			return
		case <-ticker.C:
		}
		fix, err := g.clock.align(true)
		if err != nil {
			if !failing {
				g.log.Warn("database clock not aligned with the host", "err", err)
			}
			failing = true
			continue
		}
		failing = false
		if fix.step != 0 || fix.slew.Abs() >= databaseClockMaxSlew {
			g.log.Warn("database clock was far from the host's", "step", fix.step, "slew", fix.slew)
		}
	}
}
