package daemonunitspec

// adr: 20261128180407 amendment 5 — production restores warm sandbox
// snapshots, and its prewarm list is one schedd accepts. schedd only logs an
// invalid list and then prewarms nothing.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/sched"
)

func TestProductionPrewarmsTheDefaultSandboxes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "deploy", "ansible", "group_vars", "control_plane", "agent_runs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var vars struct {
		Snapshots bool     `yaml:"faas_schedd_sandbox_snapshots"`
		Prewarm   []string `yaml:"faas_schedd_sandbox_prewarm"`
	}
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		t.Fatal(err)
	}
	if !vars.Snapshots {
		t.Error("warm sandbox snapshots are off in production")
	}
	shapes, err := sched.ParseSandboxPrewarm(strings.Join(vars.Prewarm, ","))
	if err != nil {
		t.Fatal(err)
	}
	listed := map[sched.SandboxPrewarmShape]bool{}
	for _, s := range shapes {
		if s.Base == "desktop" {
			t.Error("a warm desktop starts slower than a cold one (ADR-20261124075005 amendment 21)")
		}
		listed[s] = true
	}
	for _, vcpu := range []int{1, 2} {
		want := sched.SandboxPrewarmShape{RAMMB: 1024, VCPU: vcpu, Network: "registries"}
		if !listed[want] {
			t.Errorf("the default sandbox with %d vCPU is not prewarmed", vcpu)
		}
	}
}
