package api

import "encoding/json"

// DeploymentReadinessComplete reports whether the platform completed its
// readiness stage. Legacy deployments have no recorded stages.
func DeploymentReadinessComplete(stageState json.RawMessage) bool {
	if len(stageState) == 0 {
		return true
	}
	var stages struct {
		History []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"history"`
	}
	if json.Unmarshal(stageState, &stages) != nil {
		return false
	}
	for _, stage := range stages.History {
		if stage.Name == "readiness" && stage.Status == "completed" {
			return true
		}
	}
	return false
}
