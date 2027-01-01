package agentharness

import (
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// ResultSchemaNote tells a preset's agent that its result is checked
// (ADR-20261224190100).
const ResultSchemaNote = "Write your result to /work/output/result.json. It must match the JSON Schema in /input/" + api.AgentResultSchemaFile +
	", or the run fails."

// KeptOutputsNote tells a preset's agent that what an earlier run left is
// returned with its own files (ADR-20261223080000 amendment 1): one that was
// stopped may have left half a file.
const KeptOutputsNote = "Any files already in /work/output are from an earlier run that did not succeed, and are returned with yours. " +
	"Check them: finish those that are incomplete and delete those that are no longer wanted."

// deliveryShapes describe the result.json object of each GitHub delivery to
// a preset's agent.
var deliveryShapes = map[string]string{
	api.AgentDeliveryGitHubReview: `: an object {"body": summary, "comments": [{"path", "line", "body"}]}, posted as a review of the pull request. ` +
		`"line" is the line number in the new version of the file and must be part of the diff; add "side": "LEFT" for a removed line and "start_line" for a range`,
	api.AgentDeliveryGitHubCheck: `: an object {"conclusion": "success", "failure" or "neutral", "title", "summary"}, shown as a check on the commit`,
	api.AgentDeliveryGitHubPullRequest: `: an object {"title", "body"} for the pull request that is opened with the files you change in the repository. ` +
		`Do not commit or push. If you change nothing, none is opened`,
}

// Delivery is one delivery of a version: its type and result.json field.
type Delivery struct{ Type, Field string }

// DeliveriesNote tells a preset's agent what its GitHub deliveries read from
// result.json; "" when it has none of those.
func DeliveriesNote(deliveries []Delivery) string {
	var lines []string
	for _, d := range deliveries {
		shape, ok := deliveryShapes[d.Type]
		if !ok {
			continue
		}
		field := d.Field
		if field == "" {
			field = api.AgentDeliveryFieldFor(d.Type)
		}
		lines = append(lines, `- "`+field+`"`+shape+".")
	}
	if len(lines) == 0 {
		return ""
	}
	return "Put these fields in /work/output/result.json:\n" + strings.Join(lines, "\n")
}
