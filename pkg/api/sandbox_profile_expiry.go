package api

// SandboxBrowserProfileKeepDays is how long each plan keeps a browser or
// desktop profile nobody uses. A plan without profiles keeps a downgraded
// account's for the downgrade grace, so a downgrade never deletes recently
// used profiles at once.
func SandboxBrowserProfileKeepDays() [4]int {
	days := SandboxBrowserProfileIdleDays
	for i, d := range days {
		if d <= 0 {
			days[i] = SandboxBrowserProfileDowngradeGraceDays
		}
	}
	return days
}
