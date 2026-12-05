package api

import "encoding/json"

// DeploymentFailureEvidence is recorded stage information and the current
// traffic observed when reading a failed deployment in its own environment.
type DeploymentFailureEvidence struct {
	Stage string `json:"stage,omitempty"`
	// Nil means traffic could not be read. An empty array means that the
	// environment had no live release receiving traffic at the time of the read.
	ServingReleases *[]DeploymentServingRelease `json:"serving_releases,omitempty"`
}

type DeploymentServingRelease struct {
	DeploymentID   string `json:"deployment_id"`
	Revision       int    `json:"revision,omitempty"`
	TrafficPercent int    `json:"traffic_percent"`
}

// FailedDeploymentStage reads the last recorded failure, including on older
// servers that send stage_state without failure_evidence.
func FailedDeploymentStage(deployment DeploymentResponse) string {
	if deployment.FailureEvidence != nil && deployment.FailureEvidence.Stage != "" {
		return deployment.FailureEvidence.Stage
	}
	var stages struct {
		History []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"history"`
	}
	if json.Unmarshal(deployment.StageState, &stages) == nil {
		for i := len(stages.History) - 1; i >= 0; i-- {
			if stage := stages.History[i]; stage.Status == "failed" && stage.Name != "" {
				return stage.Name
			}
		}
	}
	return ""
}
