package main

import "github.com/onebox-faas/faas/pkg/api"

func isTerminalDeploymentStatus(status string) bool {
	switch status {
	case statusLive, deploymentStatusFailed, deploymentStatusCancelled, deploymentStatusSuperseded, deploymentStatusBuilt:
		return true
	default:
		return false
	}
}

// isCompletedDeployment keeps the temporary routable state used by hosting
// verification from becoming a CLI success. Modern deployments complete the
// readiness stage after smoke/receipt persistence; legacy rows without stage
// data may use the durable receipt as their completion proof.
func isCompletedDeployment(dep api.DeploymentResponse) bool {
	if dep.Status != statusLive {
		return isTerminalDeploymentStatus(dep.Status)
	}
	return api.DeploymentReadinessComplete(dep.StageState)
}

func isTerminalBuildStatus(status string) bool {
	switch status {
	case buildStatusSucceeded, buildStatusFailed, buildStatusCancelled:
		return true
	default:
		return false
	}
}
