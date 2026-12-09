// Package previewbrowserworkflow defines the generated environment browser job
// and verifies its shape before Gregale reruns it.
package previewbrowserworkflow

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"gopkg.in/yaml.v3"
)

const action = "poyrazK/faas/.github/actions/preview-browser-check@"
const jobID = "browser-check"

func Job(app, spec, actionSHA string) string {
	return fmt.Sprintf(`
  %s:
    name: %s
    if: ${{ github.event_name == 'deployment_status' && github.event.deployment_status.state == 'success' && github.event.deployment.task == 'gregale-deploy' && startsWith(github.event.deployment.environment, 'preview/') }}
    runs-on: ubuntu-22.04
    timeout-minutes: 35
    permissions:
      contents: read
      id-token: write
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7
        with:
          ref: ${{ github.event.deployment.sha }}
          persist-credentials: false
      - uses: actions/setup-node@949feb2413d6458794dcd2491c4babbbce0c15c1 # v7
        with:
          node-version: '24'
          package-manager-cache: false
      - uses: %s%s
        with:
          api-base: https://api.gregale.dev
          app: %s
          spec: %s
          whole-preview: 'true'
`, jobID, api.PreviewBrowserJobName, action, actionSHA, app, strconv.Quote(spec))
}

// CanRerun checks the complete job, including its permissions and steps. The
// GitHub job-level rerun API also reruns dependent jobs, so even a direct
// dependency elsewhere in the workflow disqualifies it.
func CanRerun(content []byte, app, spec string) bool {
	var workflow struct {
		Jobs        map[string]map[string]any `yaml:"jobs"`
		Env         yaml.Node                 `yaml:"env"`
		Defaults    yaml.Node                 `yaml:"defaults"`
		Concurrency yaml.Node                 `yaml:"concurrency"`
	}
	if yaml.Unmarshal(content, &workflow) != nil || workflow.Env.Kind != 0 || workflow.Defaults.Kind != 0 || workflow.Concurrency.Kind != 0 {
		return false
	}
	job := workflow.Jobs[jobID]
	steps, ok := job["steps"].([]any)
	if !ok || len(steps) != 3 {
		return false
	}
	step, _ := steps[2].(map[string]any)
	uses, _ := step["uses"].(string)
	sha, ok := strings.CutPrefix(uses, action)
	if !ok || !ci.ValidCommitSHA(sha) {
		return false
	}
	var expected map[string]map[string]any
	if yaml.Unmarshal([]byte(Job(app, spec, sha)), &expected) != nil {
		return false
	}
	// Standalone workflows generated before the deadline was extended can
	// still be rerun while customers update their pinned workflow.
	if job["timeout-minutes"] == 20 {
		expected[jobID]["timeout-minutes"] = 20
	}
	if !reflect.DeepEqual(job, expected[jobID]) {
		return false
	}
	for name, candidate := range workflow.Jobs {
		if name != jobID && (candidate["name"] == api.PreviewBrowserJobName || dependsOnBrowserJob(candidate["needs"])) {
			return false
		}
	}
	return true
}

func dependsOnBrowserJob(needs any) bool {
	switch v := needs.(type) {
	case nil:
		return false
	case string:
		return v == jobID || strings.Contains(v, "${{")
	case []any:
		for _, dependency := range v {
			name, ok := dependency.(string)
			if !ok || name == jobID || strings.Contains(name, "${{") {
				return true
			}
		}
		return false
	default:
		return true
	}
}
