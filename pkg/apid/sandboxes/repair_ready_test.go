package sandboxes_test

// Hosted repair runs in Ubuntu repair sandboxes behind its own switch
// (FAAS_SANDBOX_REPAIR), so turning on the Ubuntu preset does not launch it.

import "testing"

func TestRepairReadyNeedsItsSwitchAndTheUbuntuPreset(t *testing.T) {
	for name, tc := range map[string]struct {
		repair, base bool
		image        string
		want         bool
	}{
		"off":                          {},
		"ubuntu image without repair":  {image: "ghcr.io/poyrazk/sandbox-ubuntu@sha256:0b18"},
		"ubuntu base without repair":   {base: true},
		"repair without ubuntu":        {repair: true},
		"repair with the ubuntu image": {repair: true, image: "ghcr.io/poyrazk/sandbox-ubuntu@sha256:0b18", want: true},
		"repair with the ubuntu base":  {repair: true, base: true, want: true},
	} {
		f := newFixture(t)
		f.h.Repair, f.h.UbuntuBase, f.h.UbuntuImage = tc.repair, tc.base, tc.image
		if got := f.h.RepairReady(); got != tc.want {
			t.Errorf("%s: RepairReady = %v, want %v", name, got, tc.want)
		}
	}
}
