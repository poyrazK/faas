package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

const mcpDeployBehaviorFile = "gregale-mcp.tests.json"

type mcpDeployBehaviorGate struct {
	spec  api.MCPDeployBehaviorSpec
	count int
}

type mcpDeployBehaviorReceipt struct {
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	Code         string `json:"code,omitempty"`
	apihostingreceipt.MCPBehaviorReport
}

func loadMCPDeployBehaviorGate(dir string, cfg mcphosting.Config, o mcpDeployOptions) (*mcpDeployBehaviorGate, error) {
	if !o.checkBehavior {
		return nil, nil
	}
	if o.smokeFixtures != "" || o.allowToolExecution || o.publicationID != "" || o.acceptBehaviorChange {
		return nil, errors.New("--check-behavior cannot be combined with --fixtures, --allow-tool-execution, --publication-id or --accept-behavior-change")
	}
	// Do not give an arbitrary fixture permission to use a runtime secret.
	// Protected deployments keep the separate owner-reviewed publication path.
	if cfg.Auth.Mode != mcphosting.AuthOpen || o.tokenEnv != "" {
		return nil, errors.New("--check-behavior currently supports public tools with synthetic inputs only; use owner-reviewed publication for protected tools")
	}
	file, err := openCustomerFile(filepath.Join(dir, mcpDeployBehaviorFile))
	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", mcpDeployBehaviorFile, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, api.MCPBehaviorChecksMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", mcpDeployBehaviorFile, err)
	}
	spec, suite, err := mcphosting.LoadDeployBehavior(cfg.Endpoint, data)
	if err != nil {
		return nil, err
	}
	return &mcpDeployBehaviorGate{spec: spec, count: len(suite.Cases)}, nil
}

func (g *mcpDeployBehaviorGate) receipt(id string) mcpDeployBehaviorReceipt {
	return mcpDeployBehaviorReceipt{DeploymentID: id, Status: "not_run", MCPBehaviorReport: apihostingreceipt.MCPBehaviorReport{ChecksSHA256: g.spec.SHA256, Results: []apihostingreceipt.MCPBehaviorResult{}}}
}

func (g *mcpDeployBehaviorGate) readReceipt(ctx context.Context, c *Client, id string) mcpDeployBehaviorReceipt {
	out := g.receipt(id)
	out.Status, out.Code = "failed", "platform_evidence_missing"
	d, err := c.GetDeployment(ctx, id)
	if err != nil || d.ID != id {
		return out
	}
	r, err := apihostingreceipt.Decode(d.APIHostingReceipt)
	if err != nil || r.DeploymentID != id || r.AppID != d.AppID {
		return out
	}
	report := r.Smoke.MCPDeployBehavior
	if report == nil || report.ChecksSHA256 != g.spec.SHA256 || report.Overridden || len(report.Results) != g.count {
		return out
	}
	out.MCPBehaviorReport = *report
	out.Code = "fixture_failed"
	if r.Smoke.Status == apihostingreceipt.SmokeVerified && d.Status == statusLive && d.TrafficPercent == 0 && report.Passed == g.count && report.Failed == 0 {
		out.Status, out.Code = "passed", ""
	}
	return out
}

func printMCPBehaviorDiagnostics(out mcpDeployBehaviorReceipt) {
	if jsonOutput {
		return
	}
	for _, result := range out.Results {
		if result.Status != mcphosting.BehaviorPassed && result.Code != mcphosting.CaseNotRun {
			PrintWarn(osStderr, "MCP behavior check %q for tool %q: %s", result.Name, result.Target, behaviorResultLine(result.Name, result.Code, result.Path))
		}
	}
	PrintWarn(osStderr, "This command did not promote candidate %s (%s).", out.DeploymentID, out.Code)
}

func reportMCPBehaviorSubmissionFailure(ctx context.Context, c *Client, g *mcpDeployBehaviorGate, id string, code int) int {
	out := g.readReceipt(ctx, c, id)
	printMCPBehaviorDiagnostics(out)
	if emit := jsonOut(writeJSON(map[string]any{"deployment_id": id, "promoted": false, "behavior_checks": out})); emit != 0 {
		return emit
	}
	return code
}
