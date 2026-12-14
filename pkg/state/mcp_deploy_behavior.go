package state

import (
	"encoding/json"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

var ErrMCPDeployBehaviorRequired = errors.New("deployment requires passing platform MCP behavior checks")

func (d Deployment) MCPDeployBehavior() *api.MCPDeployBehaviorSpec {
	var s StageState
	if json.Unmarshal(d.StageState, &s) != nil {
		return nil
	}
	return s.MCPDeployBehavior
}

// PublicStageState strips fixture input and expected-response bodies. The
// outcome is exposed separately in the hosting receipt.
func (d Deployment) PublicStageState() json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(d.StageState, &fields) != nil {
		return append(json.RawMessage(nil), d.StageState...)
	}
	if _, ok := fields["mcp_deploy_behavior"]; !ok {
		return append(json.RawMessage(nil), d.StageState...)
	}
	delete(fields, "mcp_deploy_behavior")
	raw, _ := json.Marshal(fields)
	return raw
}

func (d Deployment) checkMCPDeployBehaviorTraffic(percent int) error {
	if percent <= d.TrafficPercent {
		return nil
	}
	return d.requireMCPDeployBehaviorReceipt()
}

func (d Deployment) requireMCPDeployBehaviorReceipt() error {
	spec := d.MCPDeployBehavior()
	if spec == nil {
		return nil
	}
	receipt, err := apihostingreceipt.Decode(d.APIHostingReceipt)
	if err != nil || !sameDeploymentID(receipt.DeploymentID, d.ID) || receipt.AppID != d.AppID || receipt.Smoke.Status != apihostingreceipt.SmokeVerified {
		return ErrMCPDeployBehaviorRequired
	}
	r := receipt.Smoke.MCPDeployBehavior
	if r == nil || r.ChecksSHA256 != spec.SHA256 || r.Passed < 1 || r.Failed != 0 || r.Overridden || len(r.Results) != r.Passed {
		return ErrMCPDeployBehaviorRequired
	}
	for _, result := range r.Results {
		if result.Status != "passed" || result.Code != "" {
			return ErrMCPDeployBehaviorRequired
		}
	}
	return nil
}
