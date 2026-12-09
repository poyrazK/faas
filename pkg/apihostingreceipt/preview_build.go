package apihostingreceipt

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewBuild struct {
	BuildID  string `json:"build_id"`
	Status   string `json:"status"`
	Step     string `json:"step,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
}

// Only replay commands with a recorded BuildKit process result. The command
// match selects a fixed local recipe; the deployment's text never becomes argv.
var npmBuildFailure = regexp.MustCompile(`process "/bin/sh -l?c (npm ci|npm run build)" did not complete successfully: exit code: ([1-9][0-9]{0,2})(?:$|[^0-9])`)

// NPMBuildFailureSummary extracts only the recognized step and exit code.
func NPMBuildFailureSummary(output string) string {
	if match := npmBuildFailure.FindStringSubmatch(output); match != nil {
		return fmt.Sprintf(`process "/bin/sh -c %s" did not complete successfully: exit code: %s`, match[1], match[2])
	}
	return ""
}

func ReadPreviewBuildFailure(d api.DeploymentResponse) *PreviewBuild {
	if d.Kind != "preview" || d.Status != "failed" || d.BuildID == "" ||
		(d.ErrorCode != api.CodeBuildFailed && d.ErrorCode != api.CodeDepInstallFailed) {
		return nil
	}
	match := npmBuildFailure.FindStringSubmatch(d.Error)
	if match == nil {
		for _, log := range d.ErrorRelevantLogs {
			if match = npmBuildFailure.FindStringSubmatch(log.Message); match != nil {
				break
			}
		}
	}
	if match == nil {
		return nil
	}
	code, _ := strconv.Atoi(match[2])
	if code > 255 {
		return nil
	}
	return &PreviewBuild{BuildID: d.BuildID, Status: "failed", Step: match[1], ExitCode: code}
}

func recordedPreviewBuild(d api.DeploymentResponse) *PreviewBuild {
	if d.BuildID == "" {
		return nil
	}
	if failure := ReadPreviewBuildFailure(d); failure != nil {
		return failure
	}
	var stages struct {
		History []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"history"`
	}
	if json.Unmarshal(d.StageState, &stages) == nil {
		for i := len(stages.History) - 1; i >= 0; i-- {
			stage := stages.History[i]
			if stage.Name == "image_build" {
				if stage.Status == "completed" {
					return &PreviewBuild{BuildID: d.BuildID, Status: "completed"}
				}
				break
			}
		}
	}
	return nil
}

func PinnedPreviewRepository(d api.DeploymentResponse) (string, bool) {
	if src, ok := strings.CutPrefix(d.SourceURL, "https://codeload.github.com/"); ok {
		repo, exact := strings.CutSuffix(src, "/tar.gz/"+d.CommitSHA)
		return repo, exact && api.ValidAgentRepository(repo)
	}
	src, github := strings.CutPrefix(d.SourceURL, "github://")
	repo, commit, pinned := strings.Cut(src, "@")
	return repo, github && pinned && commit == d.CommitSHA && api.ValidAgentRepository(repo)
}

func previewBuildSourceMatches(before, after api.DeploymentResponse) bool {
	repo, pinned := PinnedPreviewRepository(before)
	fixed, fixedPinned := PinnedPreviewRepository(after)
	root := func(d api.DeploymentResponse) string {
		if d.SourceRoot == "" {
			return "."
		}
		return d.SourceRoot
	}
	return pinned && fixedPinned && strings.EqualFold(repo, fixed) &&
		api.ValidPreviewReproductionRoot(root(before)) && root(before) == root(after)
}
