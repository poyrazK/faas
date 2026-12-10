package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

const mcpDeployBehaviorFile = "gregale-mcp.tests.json"

type mcpDeployBehaviorGate struct {
	suite  mcphosting.SmokeSuite
	digest string
	token  string
}

type mcpDeployBehaviorReceipt struct {
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	Code         string `json:"code,omitempty"`
	mcphosting.BehaviorReport
}

func loadMCPDeployBehaviorGate(dir string, cfg mcphosting.Config, o mcpDeployOptions) (*mcpDeployBehaviorGate, error) {
	if !o.checkBehavior {
		if o.behaviorTokenEnv != "" {
			return nil, errors.New("--behavior-token-env requires --check-behavior")
		}
		return nil, nil
	}
	if o.smokeFixtures != "" || o.allowToolExecution || o.publicationID != "" || o.acceptBehaviorChange {
		return nil, errors.New("--check-behavior cannot be combined with --fixtures, --allow-tool-execution, --publication-id or --accept-behavior-change")
	}
	if cfg.Auth.Mode != mcphosting.AuthOpen && (o.behaviorTokenEnv == "" || o.behaviorTokenEnv == o.tokenEnv) {
		return nil, errors.New("protected deploy behavior checks require --behavior-token-env with a separate, least-privilege test credential")
	}
	token, err := mcpToken(o.behaviorTokenEnv)
	if err != nil {
		return nil, err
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
	suite, _, digest, err := mcphosting.LoadBehaviorChecks(data)
	if err != nil {
		return nil, err
	}
	for _, c := range suite.Cases {
		if c.Kind != "tool" || len(c.ExpectedResult) == 0 {
			return nil, errors.New("--check-behavior requires tool cases with an expected_result; use synthetic inputs and reviewed read-only tools")
		}
	}
	return &mcpDeployBehaviorGate{suite: suite, digest: digest, token: token}, nil
}

func (g *mcpDeployBehaviorGate) receipt(id string) mcpDeployBehaviorReceipt {
	return mcpDeployBehaviorReceipt{DeploymentID: id, Status: "not_run", BehaviorReport: mcphosting.BehaviorReport{ChecksSHA256: g.digest, Results: []mcphosting.BehaviorResult{}}}
}

func (g *mcpDeployBehaviorGate) run(ctx context.Context, endpoint, id string) mcpDeployBehaviorReceipt {
	out := g.receipt(id)
	out.Status = "failed"
	ctx, cancel := context.WithTimeout(ctx, api.MCPBehaviorChecksBudget)
	defer cancel()
	client, err := mcphosting.NewClient(endpoint, g.token, mcphosting.ProtocolVersion)
	if err != nil {
		out.Code = "invalid_candidate_endpoint"
		return out
	}
	catalog, _, err := client.DiscoverCatalog(ctx)
	if err != nil {
		out.Code = "candidate_discovery_failed"
		return out
	}
	contract, err := mcphosting.NewCatalogContract(mcphosting.ProtocolVersion, catalog)
	if err != nil {
		out.Code = "candidate_catalog_invalid"
		return out
	}
	// Validate the entire suite against the catalog before making any call,
	// so a write-capable or absent tool cannot cause a partially executed suite.
	if err := mcphosting.CheckBehaviorAgainstContract(g.suite, contract); err != nil {
		out.Code = "fixture_catalog_mismatch"
		return out
	}
	report, err := mcphosting.RunBehaviorChecks(ctx, client, catalog, g.suite)
	if err != nil || len(report.Results) != len(g.suite.Cases) {
		out.Code = "fixture_run_incomplete"
		return out
	}
	report.ChecksSHA256 = g.digest
	out.BehaviorReport = report
	if report.Failed == 0 && report.Passed == len(g.suite.Cases) {
		out.Status = "passed"
	} else {
		out.Code = "fixture_failed"
	}
	return out
}
