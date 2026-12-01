// adr: 20261107122928 — amendment 8: suggest a smaller ram_mb when an app's
// measured memory peak leaves most of its RAM unused.
package api

import "fmt"

// MemoryDownsizing is a smaller ram_mb for an app whose guests' memory peak
// over the window fits in it with MemoryDownsizeHeadroomPercent to spare.
type MemoryDownsizing struct {
	// CurrentMB is the app's ram_mb; SuggestedMB the smaller size.
	CurrentMB, SuggestedMB int
	// PeakMB is the highest app memory (the guest's app cgroup) measured in
	// the window; WindowHours how much of the window was measured.
	PeakMB, WindowHours int
}

// RightSizeMemoryDown suggests a smaller ram_mb from an app's memory peak.
// guestLimitMB is the guest's app cgroup limit next to that peak: the guest
// kernel keeps appRAMMB - guestLimitMB for itself at any size. coveredHours
// is how long the peak was measured over. ok is false when the app has too
// little evidence or would not save MemoryDownsizeMinSavingMB.
func RightSizeMemoryDown(appRAMMB, peakMB, guestLimitMB, coveredHours int) (MemoryDownsizing, bool) {
	if appRAMMB <= 0 || peakMB <= 0 || guestLimitMB <= 0 || guestLimitMB > appRAMMB ||
		coveredHours < MemoryDownsizeMinCoverageHours {
		return MemoryDownsizing{}, false
	}
	kernel := appRAMMB - guestLimitMB
	// The guest kernel keeps a few tens of MB. A larger share means the
	// minutes were measured at another ram_mb (resized since, nothing woke
	// at the new size): no advice from them.
	if kernel > max(MemoryDownsizeKernelMaxMB, appRAMMB*MemoryDownsizeKernelMaxPercent/100) {
		return MemoryDownsizing{}, false
	}
	need := kernel + (peakMB*MemoryDownsizeHeadroomPercent+99)/100
	step := MemoryRightSizeStepMB
	need = max((need+step-1)/step*step, MemoryDownsizeFloorMB)
	if appRAMMB-need < MemoryDownsizeMinSavingMB {
		return MemoryDownsizing{}, false
	}
	return MemoryDownsizing{CurrentMB: appRAMMB, SuggestedMB: need, PeakMB: peakMB,
		WindowHours: min(coveredHours, MemoryDownsizeWindowHours)}, true
}

// SavingPercent is how much less a running second bills at the suggested
// size: billing charges ram_mb + PerVMOverheadMB (§4.7).
func (d MemoryDownsizing) SavingPercent() int {
	if d.CurrentMB <= 0 {
		return 0
	}
	return (d.CurrentMB - d.SuggestedMB) * 100 / (d.CurrentMB + PerVMOverheadMB)
}

// Advice says what the app used and what the smaller size saves. App health
// and debug status both show it.
func (d MemoryDownsizing) Advice() string {
	return fmt.Sprintf("Memory peaked at %d MB of %d MB over the last %s. ram_mb %d MB leaves room for %d%% of that peak and bills %d%% less per running second.",
		d.PeakMB, d.CurrentMB, hoursSpoken(d.WindowHours), d.SuggestedMB, MemoryDownsizeHeadroomPercent, d.SavingPercent())
}

// hoursSpoken is whole days from two days up, hours below.
func hoursSpoken(h int) string {
	if h >= 48 {
		return fmt.Sprintf("%d days", h/24)
	}
	return fmt.Sprintf("%d hours", h)
}
