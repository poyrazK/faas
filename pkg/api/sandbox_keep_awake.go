package api

// SandboxKeepAwake lets a background command keep its session running while
// nobody is connected (ADR-20261227143703 amendment 1). The command stops at
// its timeout, at the plan's run limit or when SpendLimitCents is used up,
// whichever comes first.
type SandboxKeepAwake struct {
	// SpendLimitCents is required: the most the session's running time may
	// cost while this command runs, priced at the most memory its VM can use
	// and ignoring the plan's included GB-hours. Storage and other services
	// are not part of it.
	SpendLimitCents int64 `json:"spend_limit_cents"`
	// QuietMillis lets the session pause as an idle one once the command has
	// neither printed nor been sent input for this long. The command stops
	// with the session and goes on when a call resumes it, not by itself, so
	// give a command that works in silence no shorter time than its
	// silences. 0 counts it until it exits.
	QuietMillis int64 `json:"quiet_ms,omitempty"`
}

// Validate checks the limits that need no session.
func (k *SandboxKeepAwake) Validate() *Problem {
	switch {
	case k == nil:
		return nil
	case k.SpendLimitCents < 1 || k.SpendLimitCents > SandboxKeepAwakeSpendMaxCents:
		return ErrValidation("keep_awake.spend_limit_cents is required and must be between 1 and 100000")
	case k.QuietMillis < 0 || k.QuietMillis > int64(SandboxPersistentRunMaxSec[len(SandboxPersistentRunMaxSec)-1])*1000:
		return ErrValidation("keep_awake.quiet_ms must be between 0 and 604800000")
	}
	return nil
}

// SandboxHourMillicentsMax is the most one running hour of a session of
// ramMB can cost, rounded up: its VM's memory cap and the per-VM overhead at
// the compute rate.
func SandboxHourMillicentsMax(ramMB int) int64 {
	mb := int64(AppVMMemoryMaxMB(ramMB) + PerVMOverheadMB)
	return (mb*OverageMillicentsPerGBHour + MBPerGB - 1) / MBPerGB
}

// SandboxSpendMillis is the running time cents pays for at hourMillicents,
// rounded down; 0 when the rate is unknown.
func SandboxSpendMillis(cents, hourMillicents int64) int64 {
	if cents <= 0 || hourMillicents <= 0 {
		return 0
	}
	return min(cents, SandboxKeepAwakeSpendMaxCents) * MillicentsPerCent * SecondsPerHour * 1000 / hourMillicents
}

// SandboxKeepAwakeMaxSec is the longest a keep_awake command may run: the
// session's own limit on the plan.
func SandboxKeepAwakeMaxSec(plan Plan, kind string) int {
	if kind == SandboxKindPersistent {
		return SandboxPersistentRunMaxSec[plan.PlanIndex()]
	}
	return SandboxMaxLifetimeSec[plan.PlanIndex()]
}
