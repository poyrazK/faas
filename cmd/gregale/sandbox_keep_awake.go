package main

// Commands that keep a sandbox running with nobody connected
// (ADR-20261227143703 amendment 1), and what they can cost.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// parseSandboxSpendLimit reads --spend-limit, in dollars, as cents.
func parseSandboxSpendLimit(value string) (int64, error) {
	millicents, err := parseUSDMillicents(strings.TrimPrefix(strings.TrimSpace(value), "$"))
	if err != nil || millicents%api.MillicentsPerCent != 0 || millicents < api.MillicentsPerCent ||
		millicents > api.SandboxKeepAwakeSpendMaxCents*api.MillicentsPerCent {
		return 0, fmt.Errorf("--spend-limit takes a dollar amount from 0.01 to %d, such as 2 or 0.50", api.SandboxKeepAwakeSpendMaxCents/100)
	}
	return millicents / api.MillicentsPerCent, nil
}

// newSandboxKeepAwake checks the three flags together; nil without
// --keep-awake.
func newSandboxKeepAwake(on, background bool, spend string, quiet time.Duration) (*api.SandboxKeepAwake, error) {
	switch {
	case !on && (spend != "" || quiet != 0):
		return nil, errors.New("--spend-limit and --quiet-after need --keep-awake")
	case !on:
		return nil, nil
	case !background:
		return nil, errors.New("--keep-awake requires --background")
	case spend == "":
		return nil, errors.New("--keep-awake requires --spend-limit: the sandbox is billed while the command runs, with nobody connected")
	case quiet != 0 && quiet < time.Second:
		return nil, errors.New("--quiet-after must be at least 1s")
	}
	cents, err := parseSandboxSpendLimit(spend)
	if err != nil {
		return nil, err
	}
	k := &api.SandboxKeepAwake{SpendLimitCents: cents, QuietMillis: quiet.Milliseconds()}
	if prob := k.Validate(); prob != nil {
		return nil, errors.New(prob.Detail)
	}
	return k, nil
}

// sandboxKeepAwakePrice says what a session of ramMB costs at most, and how
// long the limit lasts at that price.
func sandboxKeepAwakePrice(ramMB int, cents int64) string {
	rate := api.SandboxHourMillicentsMax(ramMB)
	lasts := time.Duration(api.SandboxSpendMillis(cents, rate)) * time.Millisecond
	hourly := (rate + api.MillicentsPerCent - 1) / api.MillicentsPerCent
	return fmt.Sprintf("A %d MB sandbox costs at most %s for each hour it runs. %s lasts at least %s; your plan's own limit can end it sooner.",
		ramMB, centsUSD(hourly), centsUSD(cents), roundSandboxSpend(lasts))
}

// roundSandboxSpend rounds down: the text promises at least this long.
func roundSandboxSpend(d time.Duration) string {
	if d < time.Hour {
		return d.Truncate(time.Second).String()
	}
	d = d.Truncate(time.Minute)
	return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
}
