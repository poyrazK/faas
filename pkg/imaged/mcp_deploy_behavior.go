package imaged

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/state"
)

// ApplyMCPDeployBehavior runs a deployment-pinned suite as part of required
// hosting verification. No listing, caller-reported pass, or bearer token is
// used by this path. Results are written with the platform hosting receipt.
func ApplyMCPDeployBehavior(ctx context.Context, g ToolContractGate, app state.App, dep state.Deployment, smoke apihostingreceipt.SmokeResult) (apihostingreceipt.SmokeResult, error) {
	spec := dep.MCPDeployBehavior()
	if spec == nil || smoke.Status != apihostingreceipt.SmokeVerified {
		return smoke, nil
	}
	canonical, suite, err := mcphosting.LoadDeployBehavior(spec.Endpoint, spec.Fixtures)
	if err != nil || canonical.SHA256 != spec.SHA256 {
		return contractUnavailable(smoke, apihostingreceipt.SmokeErrorContractUnavailable, errors.New("stored MCP deploy behavior specification is invalid"))
	}
	budget := api.MCPContractGateBudget + api.MCPBehaviorChecksBudget
	run, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	discovery, cancelDiscover := context.WithTimeout(run, api.MCPContractGateBudget)
	session, err := g.Verifier.OpenCandidateSession(discovery, app.Slug, dep.ID, HostingHealthPath(app, dep), budget+15*time.Second)
	if err != nil {
		cancelDiscover()
		return contractUnavailable(smoke, apihostingreceipt.SmokeErrorGatewayUnavailable, errors.New("MCP candidate session unavailable"))
	}
	_, client, catalog, err := discoverCandidateContract(discovery, session, spec.Endpoint, "", mcphosting.ProtocolVersion)
	cancelDiscover()
	if err != nil {
		if ctx.Err() != nil {
			return smoke, ctx.Err()
		}
		return contractUnavailable(smoke, apihostingreceipt.SmokeErrorContractUnavailable, errors.New("MCP behavior catalog unavailable for the candidate"))
	}
	report, rejected := mcphosting.RejectDeployBehaviorCatalog(suite, catalog)
	if !rejected {
		checks, cancelChecks := context.WithTimeout(run, api.MCPBehaviorChecksBudget)
		report, err = mcphosting.RunBehaviorChecks(checks, client, catalog, suite)
		cancelChecks()
		if ctx.Err() != nil {
			return smoke, ctx.Err()
		}
		if err != nil {
			return contractUnavailable(smoke, apihostingreceipt.SmokeErrorContractUnavailable, errors.New("MCP behavior checks did not complete"))
		}
	}
	holder := state.MCPContractCheck{}
	smoke.MCPDeployBehavior, err = recordBehavior(&holder, &report, spec.SHA256)
	if err != nil {
		return contractUnavailable(smoke, apihostingreceipt.SmokeErrorContractUnavailable, err)
	}
	if report.Failed != 0 || report.Passed != len(suite.Cases) {
		smoke.Status = apihostingreceipt.SmokeFailed
		smoke.ErrorCode = apihostingreceipt.SmokeErrorMCPBehaviorFailed
		findings := make([]string, 0, len(report.Results))
		for _, row := range report.Results {
			if row.Status != mcphosting.BehaviorPassed && row.Code != mcphosting.CaseNotRun {
				findings = append(findings, fmt.Sprintf("%q (%q): %s", row.Name, row.Target, row.Code))
			}
			if len(findings) >= api.MCPContractBreakingSummaryMax {
				break
			}
		}
		smoke.Error = "MCP deployment behavior checks failed"
		if len(findings) > 0 {
			smoke.Error += ": " + strings.Join(findings, "; ")
		}
	}
	return smoke, nil
}
