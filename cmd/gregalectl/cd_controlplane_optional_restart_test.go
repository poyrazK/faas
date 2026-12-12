package main_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCDControlPlaneRestartsEveryBundledOptionalUnit: deployctl restarts only
// daemonunitspec.Registry, so an optional unit the release bundles reaches
// the new binary only through its own post-activation step. agentd had none
// and production ran rc.398's agentd through rc.404.
func TestCDControlPlaneRestartsEveryBundledOptionalUnit(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-controlplane.yml"))
	if err != nil {
		t.Fatalf("read cd-controlplane workflow: %v", err)
	}
	workflow := string(body)
	deploy := strings.Index(workflow, "deployctl deploy ${RELEASE_ID}")
	if deploy < 0 {
		t.Fatal("cd-controlplane no longer runs deployctl deploy ${RELEASE_ID}")
	}
	bundled := regexp.MustCompile(`optional-systemd/(faas-[a-z0-9-]+\.service)"`).FindAllStringSubmatch(workflow, -1)
	if len(bundled) == 0 {
		t.Fatal("cd-controlplane bundles no optional units")
	}
	for _, m := range bundled {
		unit := m[1]
		restart := strings.LastIndex(workflow, "systemctl restart "+unit)
		if restart < deploy {
			t.Errorf("%s is bundled into optional-systemd but no step restarts it after deployctl deploy", unit)
		}
	}
}
