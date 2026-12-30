// adr: 20261223120000
package gregalemanifest

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentsOnly(t *testing.T) {
	const agents = "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: agents/triage.md\n"
	for _, tc := range []struct{ name, yaml, want string }{
		{"agents alone", "agents_only: true\n" + agents, ""},
		{"labels and schema version", "schema_version: 1\nagents_only: true\nlabels: { team: core }\n" + agents, ""},
		{"no agents", "agents_only: true\n", "declare at least one agent"},
		{"worker", "agents_only: true\nworker: { scale: { min: 1, max: 1 } }\n" + agents, "agents_only: worker"},
		{"release command", "agents_only: true\nrelease: { command: ./migrate }\n" + agents, "agents_only: release"},
		{"access", "agents_only: true\naccess: public\n" + agents, "agents_only: access"},
		{"cron", "agents_only: true\ntriggers:\n  - { kind: cron, schedule: '0 * * * *', path: /tick }\n" + agents, "agents_only: triggers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseBytes([]byte(tc.yaml))
			if err == nil {
				err = m.ValidateForPlan(api.PlanPro)
			}
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
