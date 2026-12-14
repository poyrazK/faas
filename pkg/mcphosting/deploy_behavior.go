package mcphosting

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// LoadDeployBehavior accepts only explicit tool result checks. This gate
// doesn't perform actions during background monitoring or store credentials.
func LoadDeployBehavior(endpoint string, raw []byte) (api.MCPDeployBehaviorSpec, SmokeSuite, error) {
	var spec api.MCPDeployBehaviorSpec
	if !api.ValidMCPProbeEndpointPath(endpoint) {
		return spec, SmokeSuite{}, errors.New("invalid MCP behavior endpoint path")
	}
	suite, canonical, digest, err := LoadBehaviorChecks(raw)
	if err != nil {
		return spec, SmokeSuite{}, err
	}
	for _, c := range suite.Cases {
		if c.Kind != "tool" || len(c.ExpectedResult) == 0 {
			return spec, SmokeSuite{}, errors.New("deployment behavior checks require tool cases with an expected_result")
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(c.ExpectedResult, &fields) == nil && len(fields) == 0 && c.Match == MatchSubset {
			return spec, SmokeSuite{}, fmt.Errorf("behavior check %q must assert at least one result field or use exact matching", c.Name)
		}
	}
	return api.MCPDeployBehaviorSpec{Endpoint: endpoint, Fixtures: canonical, SHA256: digest}, suite, nil
}

// RejectDeployBehaviorCatalog checks the whole suite before tool execution.
// A single rejected tool stops the suite; other rows are marked not run.
func RejectDeployBehaviorCatalog(suite SmokeSuite, catalog Catalog) (BehaviorReport, bool) {
	out := BehaviorReport{Results: make([]BehaviorResult, 0, len(suite.Cases))}
	rejected := false
	for _, c := range suite.Cases {
		code := CaseToolNotFound
		for _, t := range catalog.Tools {
			if t.Name == c.Target {
				code = CaseToolNotReadOnly
				if declaresReadOnly(t.Annotations) {
					code = CaseNotRun
				}
				break
			}
		}
		rejected = rejected || code != CaseNotRun
		out.Results = append(out.Results, BehaviorResult{Name: c.Name, Kind: c.Kind, Target: truncateUTF8(c.Target, behaviorTargetMaxBytes), Status: BehaviorFailed, Code: code})
		out.Failed++
	}
	return out, rejected
}
