// adr: 20261214102716 §3 — a browser start frame's request rules are
// {revision, rules}, checked again before they reach the guest's environment.
package vmmdgrpc

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxStartCarriesRequestRules(t *testing.T) {
	rules := `{"revision":3,"rules":[{"id":"ads","url":"**/ads/**","action":"block"}]}`
	frame := dockerStartFrame("base/runner-agent-amd64.ext4")
	frame.Docker, frame.Browser, frame.BrowserRequestRules = false, true, []byte(rules)
	if wake, problem := sandboxStartFromProto(frame); problem != nil || string(wake.RequestRules) != rules {
		t.Fatalf("start = %q, %v", wake.RequestRules, problem)
	}
	for name, raw := range map[string]string{
		"a bare list (no revision)": `[{"id":"ads","url":"**/ads/**","action":"block"}]`,
		"revision 0":                `{"revision":0,"rules":[]}`,
		"a read":                    `{"get":true}`,
		"a bad action":              `{"revision":1,"rules":[{"id":"x","url":"**","action":"explode"}]}`,
	} {
		frame.BrowserRequestRules = []byte(raw)
		if _, problem := sandboxStartFromProto(frame); problem == nil || problem.Code != api.CodeValidation {
			t.Errorf("%s = %v, want a validation problem", name, problem)
		}
	}
	frame.Browser, frame.BrowserRequestRules = false, []byte(rules)
	if _, problem := sandboxStartFromProto(frame); problem == nil {
		t.Error("rules on a session without a browser were taken")
	}
}
