package previewbrowserworkflow

import (
	"strings"
	"testing"
)

func TestCanRerunOnlyStandaloneGeneratedBrowserJob(t *testing.T) {
	const app, spec = "web", "tests/preview.spec.ts"
	workflow := "jobs:\n" + Job(app, spec, strings.Repeat("a", 40))
	for _, test := range []struct {
		name, contents string
		want           bool
	}{
		{"generated job", workflow, true},
		{"legacy generated deadline", strings.Replace(workflow, "timeout-minutes: 35", "timeout-minutes: 20", 1), true},
		{"unrecognized deadline", strings.Replace(workflow, "timeout-minutes: 35", "timeout-minutes: 60", 1), false},
		{"independent job", workflow + "  deploy:\n    runs-on: ubuntu-22.04\n", true},
		{"dependent job", workflow + "  deploy:\n    needs: [browser-check]\n", false},
		{"dependent scalar", workflow + "  deploy:\n    needs: browser-check\n", false},
		{"modified checkout", strings.Replace(workflow, "persist-credentials: false", "persist-credentials: true", 1), false},
		{"workflow environment", "env:\n  NODE_OPTIONS: --require ./custom.js\n" + workflow, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CanRerun([]byte(test.contents), app, spec); got != test.want {
				t.Fatalf("CanRerun = %v, want %v", got, test.want)
			}
		})
	}
}
