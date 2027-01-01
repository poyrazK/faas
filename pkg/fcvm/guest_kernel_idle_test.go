package fcvm

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// An idle guest must stop its scheduler tick. With a periodic tick every idle
// vCPU wakes the host CONFIG_HZ (250) times a second, which costs a few
// percent of a core for each resident VM. Measured on prod 2027-01-01 with
// the tickless config: 4-17 wakeups/s and 0.04-0.23% of a core.
//
// The options come from Firecracker's config, not from ours, so a version
// bump could change them unnoticed. testdata/guest-kernel.config is a copy of
// the config that fc_kernel_config_url names. The check lives here and not in
// scripts/build-firecracker-kernel.sh because any edit to that script forces
// a kernel rebuild (see scripts/reuse-release-kernel.sh).
func TestGuestKernelIdlesWithoutTick(t *testing.T) {
	defaults, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "firecracker", "defaults", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^fc_kernel_config_sha256: "([0-9a-f]{64})"`).FindSubmatch(defaults)
	if pin == nil {
		t.Fatal("no fc_kernel_config_sha256 in the firecracker role defaults")
	}
	config, err := os.ReadFile(filepath.Join("testdata", "guest-kernel.config"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(config)
	if got := hex.EncodeToString(sum[:]); got != string(pin[1]) {
		t.Fatalf("testdata/guest-kernel.config has sha256 %s, the role pins %s: download fc_kernel_config_url to that file", got, pin[1])
	}

	options := map[string]bool{}
	for _, line := range strings.Split(string(config), "\n") {
		options[line] = true
	}
	for _, want := range []string{
		"CONFIG_NO_HZ_IDLE=y",      // stop the tick when a vCPU is idle
		"CONFIG_HIGH_RES_TIMERS=y", // one-shot timers, which tickless idle needs
	} {
		if !options[want] {
			t.Errorf("the guest kernel config lacks %s: idle vCPUs would keep waking the host", want)
		}
	}
	if options["CONFIG_HZ_PERIODIC=y"] {
		t.Error("the guest kernel config sets CONFIG_HZ_PERIODIC: idle vCPUs would keep waking the host")
	}

	for name, args := range map[string]string{
		"cold boot": withGuestTimer(coldBootArgs),
		"execution": withGuestTimer(executionBootArgs),
	} {
		for _, arg := range strings.Fields(args) {
			switch arg {
			case "nohz=off", "nohz=0", "highres=off", "highres=0", "idle=poll", "nolapic_timer":
				t.Errorf("the %s arguments contain %q, which keeps idle vCPUs running", name, arg)
			}
		}
	}
}
