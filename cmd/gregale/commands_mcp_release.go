package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

type mcpReleaseRole struct {
	Name          string                   `json:"name"`
	TokenEnv      string                   `json:"token_env,omitempty"`
	Baseline      string                   `json:"baseline"`
	Authorization *mcpReleaseAuthorization `json:"authorization,omitempty"`
	contract      mcphosting.Contract
	token         string
}

type mcpCatalogPinReceipt struct {
	DiscoveryDeploymentID string `json:"discovery_deployment_id"`
	SHA256                string `json:"sha256"`
	expectedServing       *string
	expectedAppID         string
	requireReviewedTools  bool
}

func validateMCPDeploymentCatalogPin(pin *mcpCatalogPinReceipt, health mcpCatalogHealthReport) error {
	if pin == nil || pin.SHA256 == "" {
		return nil
	}
	if !health.Supported {
		return errors.New("pinned candidate no longer exposes catalog integrity")
	}
	if health.CatalogSHA256 != pin.SHA256 {
		return fmt.Errorf("pinned candidate catalog digest %q differs from discovered digest %q", health.CatalogSHA256, pin.SHA256)
	}
	if !health.Healthy {
		if health.Error != "" {
			return fmt.Errorf("pinned candidate catalog is unhealthy: %s", health.Error)
		}
		return errors.New("pinned candidate catalog is unhealthy")
	}
	return nil
}

func validateMCPDeploymentCatalogFleetPin(pin *mcpCatalogPinReceipt, fleet mcpCatalogFleetHealthReport) error {
	if pin == nil || pin.SHA256 == "" {
		return nil
	}
	if !fleet.Supported {
		if fleet.Error != "" {
			return fmt.Errorf("pinned candidate catalog health is unavailable: %s", fleet.Error)
		}
		return errors.New("pinned candidate no longer exposes catalog integrity")
	}
	if !fleet.Healthy {
		if fleet.Error != "" {
			return fmt.Errorf("pinned candidate replica catalog check failed: %s", fleet.Error)
		}
		return errors.New("pinned candidate replica catalog check is incomplete")
	}
	for _, replica := range fleet.Replicas {
		if err := validateMCPDeploymentCatalogPin(pin, replica); err != nil {
			return fmt.Errorf("replica %s: %w", replica.InstanceID, err)
		}
	}
	return nil
}

func loadMCPReleasePolicy(path string) ([]mcpReleaseRole, error) {
	return loadMCPReleasePolicyWithTokens(path, true)
}

func loadMCPReleasePolicyWithTokens(path string, withTokens bool) ([]mcpReleaseRole, error) {
	if path == "" {
		return nil, nil
	}
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var policy struct {
		Version int              `json:"version"`
		Roles   []mcpReleaseRole `json:"roles"`
	}
	body, err := io.ReadAll(io.LimitReader(f, api.MCPReleasePolicyMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > api.MCPReleasePolicyMaxBytes {
		return nil, errors.New("MCP release policy exceeds 64 KiB")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(&policy); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("release policy must contain one JSON object")
	}
	if policy.Version != 1 || len(policy.Roles) == 0 || len(policy.Roles) > api.MCPReleaseMaxRoles {
		return nil, errors.New("release policy version 1 requires 1-32 roles")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	seen := map[string]bool{}
	for i := range policy.Roles {
		r := &policy.Roles[i]
		if r.Name == "" || seen[r.Name] || r.Baseline == "" {
			return nil, errors.New("release roles require unique names and baseline paths")
		}
		seen[r.Name] = true
		if withTokens {
			r.token, err = mcpToken(r.TokenEnv)
			if err != nil {
				return nil, fmt.Errorf("role %s: %w", r.Name, err)
			}
		}
		baseline, err := root.Open(r.Baseline)
		if err != nil {
			return nil, err
		}
		r.contract, err = mcphosting.ReadContract(baseline)
		err = errors.Join(err, baseline.Close())
		if err != nil {
			return nil, fmt.Errorf("role %s baseline: %w", r.Name, err)
		}
		if r.contract.Version != 2 {
			return nil, fmt.Errorf("role %s requires a full catalog format-2 baseline", r.Name)
		}
	}
	for i := range policy.Roles {
		validate := validateMCPAuthorizationDeclarations
		if withTokens {
			validate = loadMCPRoleAuthorization
		}
		if err := validate(&policy.Roles[i]); err != nil {
			return nil, fmt.Errorf("role %s authorization: %w", policy.Roles[i].Name, err)
		}
	}
	return policy.Roles, nil
}

func mcpServingDeployment(ctx context.Context, c *Client, slug, candidate string) (string, error) {
	deps, err := c.ListAppDeploymentsAll(ctx, slug)
	if err != nil {
		return "", err
	}
	serving := ""
	for _, dep := range deps {
		if dep.ID == candidate || dep.Status != statusLive || dep.TrafficPercent == 0 {
			continue
		}
		if dep.TrafficPercent != 100 || serving != "" {
			return "", errors.New("MCP promotion requires a single serving revision; resolve the traffic split first")
		}
		serving = dep.ID
	}
	return serving, nil
}

// mcpPreferredRequestTimeoutS is the request budget a first MCP release asks
// for when the app has none: agent tool calls (fetches, reports, LLM calls)
// routinely outlive the platform's 30 s HTTP default, which answered them
// with 503 request_budget_exceeded. Capped at the plan's ceiling.
const mcpPreferredRequestTimeoutS = 300

// mcpDefaultRequestTimeout returns the timeout to set on a first MCP release,
// or 0 to keep the app's own (explicitly configured or already at the cap).
func mcpDefaultRequestTimeout(app api.AppResponse) int {
	if app.RequestTimeoutS > 0 {
		return 0
	}
	timeout := mcpPreferredRequestTimeoutS
	if ceiling := int(app.EffectiveLimits.RequestBudgetMaxMS / 1000); ceiling > 0 && ceiling < timeout {
		timeout = ceiling
	}
	if current := int(app.EffectiveLimits.RequestBudgetMS / 1000); current >= timeout {
		return 0
	}
	return timeout
}

// mcpServingIngressReady refuses to replace a serving app whose ingress would
// hide an MCP server from its clients. Opening a protected app stays an
// explicit owner decision, so the error names the exact commands.
func mcpServingIngressReady(slug string, app api.AppResponse) error {
	var fixes []string
	if app.RequireAuthn {
		fixes = append(fixes, "gregale app "+slug+" --no-require-authn")
	}
	if app.PublicAuth.Mode != api.AppPublicAuthModeOpen {
		fixes = append(fixes, "gregale app "+slug+" --public-auth open")
	}
	if !app.StreamingEnabled {
		fixes = append(fixes, "gregale app "+slug+" --streaming-enabled")
	}
	if len(fixes) == 0 {
		return nil
	}
	return fmt.Errorf("app %s already serves traffic behind ingress MCP clients cannot pass (a Gregale API key or public-auth gate, or streaming off); MCP access is controlled by gregale-mcp.json instead. To serve it as an MCP server, run: %s", slug, strings.Join(fixes, "; "))
}

// precheckMCPServingIngress fails before any upload or build when the target
// app already serves behind ingress the release would later refuse.
func precheckMCPServingIngress(ctx context.Context, c *Client, slug string) error {
	app, err := c.GetApp(ctx, slug)
	if err != nil {
		if isNotFound(err) {
			return nil
		}
		return err
	}
	serving, err := mcpServingDeployment(ctx, c, slug, "")
	if err != nil || serving == "" {
		return err
	}
	return mcpServingIngressReady(slug, app)
}

func mcpCandidatePreview(ctx context.Context, c *Client, id string, cfg mcphosting.Config) (string, error) {
	preview, err := c.GetDeploymentURL(ctx, id)
	if err != nil {
		return "", err
	}
	if !preview.Alive || preview.URL == "" {
		return "", errors.New("MCP candidate requires an available deployment preview URL")
	}
	return cfg.URL(preview.URL)
}

func prepareMCPCandidate(ctx context.Context, c *Client, slug, id string, cfg mcphosting.Config) (string, string, string, error) {
	dep, err := c.GetDeployment(ctx, id)
	if err != nil {
		return "", "", "", err
	}
	app, err := c.GetApp(ctx, slug)
	if err != nil {
		return "", "", "", err
	}
	if dep.AppID != app.ID || dep.Status != statusLive || dep.TrafficPercent != 0 {
		return "", "", "", errors.New("MCP candidate must be live with zero production traffic")
	}
	endpoint, err := cfg.URL(canonicalAppURL(app))
	if err != nil {
		return "", "", "", err
	}
	if cfg.Auth.Mode != mcphosting.AuthOpen && cfg.Auth.Resource != endpoint {
		return "", "", "", fmt.Errorf("auth.resource must match the canonical endpoint %s", endpoint)
	}
	if app.MaintenanceMode {
		return "", "", "", errors.New("clear app maintenance before verifying an MCP candidate")
	}
	serving, err := mcpServingDeployment(ctx, c, slug, id)
	if err != nil {
		return "", "", "", err
	}
	if serving != "" {
		if err := mcpServingIngressReady(slug, app); err != nil {
			return "", "", "", err
		}
	}
	if serving == "" {
		enabled, require := true, false
		update := api.UpdateAppRequest{StreamingEnabled: &enabled, RequireAuthn: &require, PublicAuth: &api.PublicAuthBlock{Mode: api.AppPublicAuthModeOpen}}
		if timeout := mcpDefaultRequestTimeout(app); timeout > 0 {
			update.RequestTimeoutS = &timeout
		}
		if _, err = c.UpdateApp(ctx, slug, update); err != nil {
			return "", "", "", err
		}
	}
	candidate, err := mcpCandidatePreview(ctx, c, id, cfg)
	return endpoint, candidate, serving, err
}

func verifyMCPRoles(ctx context.Context, candidate string, roles []mcpReleaseRole) ([]map[string]any, error) {
	entries := make([]map[string]any, len(roles))
	errors := make([]error, len(roles))
	runMCPVerificationJobs(ctx, len(roles), func(ctx context.Context, index int) {
		entries[index], errors[index] = verifyMCPRole(ctx, candidate, roles[index])
	})
	checks := make([]map[string]any, 0, len(roles))
	for index, entry := range entries {
		if entry != nil {
			checks = append(checks, entry)
		}
		if errors[index] != nil {
			return checks, errors[index]
		}
	}
	return checks, nil
}

func verifyMCPRole(ctx context.Context, candidate string, role mcpReleaseRole) (map[string]any, error) {
	probe, err := mcphosting.NewClient(candidate, role.token, role.contract.ProtocolVersion)
	if err != nil {
		return nil, err
	}
	catalog, _, err := probe.DiscoverCatalog(ctx)
	if err != nil {
		return nil, fmt.Errorf("role %s discovery: %w", role.Name, err)
	}
	var contract mcphosting.Contract
	if role.contract.Version == 1 {
		contract, err = mcphosting.NewContract(probe.Version, catalog.Tools)
	} else {
		contract, err = mcphosting.NewCatalogContract(probe.Version, catalog)
	}
	if err != nil {
		return nil, err
	}
	diff, err := mcphosting.CompareContractsWithOptions(role.contract, contract, mcphosting.ContractDiffOptions{StrictCatalog: true})
	if err != nil {
		return nil, err
	}
	entry := map[string]any{"role": role.Name, "diff": diff}
	if role.Authorization != nil {
		authorization := probe.CheckAuthorization(ctx, role.Authorization.AuthorizationExpectations, catalog, role.Authorization.insufficientToken)
		entry["authorization"] = authorization
		if !mcpAuthorizationChecksPassed(authorization) {
			return entry, fmt.Errorf("role %s authorization expectations failed; promotion blocked", role.Name)
		}
	}
	if !diff.Compatible {
		return entry, fmt.Errorf("role %s catalog requires review; capture and review its baseline before promoting", role.Name)
	}
	return entry, nil
}

func finishMCPDeployWithSmoke(ctx context.Context, c *Client, path, slug, id string, cfg mcphosting.Config, token string, roles []mcpReleaseRole, audit *mcpAccessAuditOptions, smoke *mcpSmokeGate, pin ...*mcpCatalogPinReceipt) int {
	// Management publication plans pin the app and serving baseline before the
	// build. Check these before ingress changes or executing any tool fixture.
	if len(pin) > 0 && pin[0] != nil {
		if err := checkMCPPublicationBaseline(ctx, c, slug, id, pin[0]); err != nil {
			return printErr("MCP publication baseline", err)
		}
	}
	endpoint, candidate, serving, err := prepareMCPCandidate(ctx, c, slug, id, cfg)
	if err != nil {
		return printErr("MCP candidate", err)
	}
	if len(pin) > 0 && pin[0] != nil && pin[0].expectedServing != nil && serving != *pin[0].expectedServing {
		return printErr("MCP publication baseline", errors.New("serving release changed since review; candidate remains unpromoted"))
	}
	probe, err := mcphosting.NewClient(candidate, token, mcphosting.ProtocolVersion)
	if err != nil {
		return printErr("MCP endpoint", err)
	}
	if cfg.Auth.Mode == "external-oauth" {
		probe.ExpectedAuth = &cfg.Auth
	}
	report := mcpReleaseDoctor(ctx, probe, cfg.Legacy)
	catalogHealth := probeMCPCatalogDeployment(ctx, c, slug, id, candidate, 2*time.Second)
	protocolRoles := roles
	if len(protocolRoles) == 0 {
		protocolRoles = []mcpReleaseRole{{Name: "default", token: token}}
	}
	protocolQualification := qualifyMCPProtocolDeployment(ctx, c, slug, id, candidate, cfg.Endpoint, protocolRoles, 2*time.Second)
	catalogIntegrity := map[string]any{"deployment_id": id, "health": catalogHealth}
	protocolIntegrity := map[string]any{"deployment_id": id, "endpoint": cfg.Endpoint, "qualification": protocolQualification}
	var pinErr error
	if len(pin) > 0 && pin[0] != nil {
		catalogIntegrity["pin"] = pin[0]
		pinErr = validateMCPDeploymentCatalogFleetPin(pin[0], catalogHealth)
		if pin[0].requireReviewedTools {
			pinErr = errors.Join(pinErr, validateMCPReviewedToolCatalog(cfg, report))
		}
	}
	receipt := map[string]any{
		"app": slug, "deployment_id": id, "endpoint": endpoint, "candidate_endpoint": candidate,
		"auth_mode": cfg.Auth.Mode, "verification": report, "promoted": false,
		"connection":         mcphosting.ConnectionConfig(slug, endpoint),
		"catalog_integrity":  catalogIntegrity,
		"protocol_integrity": protocolIntegrity,
	}
	if smoke != nil && smoke.behavior != nil {
		receipt["behavior_checks"] = smoke.behavior.receipt(id)
		receipt["previous_serving_deployment_id"] = serving
	}
	if pinErr != nil {
		receipt["promotion_error"] = pinErr.Error()
	}
	if !protocolQualification.Qualified {
		protocolErr := protocolQualification.Error
		if protocolErr == "" {
			protocolErr = "one or more candidate replicas failed exact-instance MCP protocol qualification"
		}
		receipt["promotion_error"] = protocolErr
	}
	readiness, ready := checkMCPReleaseReadiness(ctx, candidate, id, protocolRoles)
	receipt["readiness"] = readiness
	if !ready {
		receipt["promotion_error"] = "Public MCP readiness failed; candidate remains unpromoted"
	}
	if report.OK && pinErr == nil && protocolQualification.Qualified && ready {
		deployment, policyErr := c.GetDeployment(ctx, id)
		var policy api.MCPReadinessPolicy
		if policyErr == nil {
			if deployment.Scope == "" || deployment.Scope == api.DefaultEnvScope {
				policy, policyErr = c.GetMCPReadinessPolicy(ctx, slug)
			} else {
				policy, policyErr = c.GetMCPReadinessPolicy(ctx, slug, deployment.Scope)
			}
		}
		if policyErr != nil {
			ready = false
			receipt["promotion_error"] = "Platform readiness policy unavailable"
		} else if policy.Enabled {
			stored := []api.MCPReadinessEvidence{}
			for _, required := range policy.Roles {
				matched := false
				for _, role := range protocolRoles {
					if role.Name != required.Name {
						continue
					}
					matched = true
					token := role.token
					if required.Monitor.ManagedOAuth() {
						token = ""
					}
					evidence, e := c.ProbeMCPReadiness(ctx, id, required.Name, token)
					if e != nil || !evidence.Passed || evidence.DeploymentID != id || evidence.Role != required.Name || evidence.PolicyRevision != policy.Revision {
						ready = false
						break
					}
					stored = append(stored, evidence)
				}
				if !matched {
					ready = false
				}
				if !ready {
					break
				}
			}
			receipt["platform_readiness"] = stored
			if !ready {
				receipt["promotion_error"] = "Fresh platform readiness evidence required for every configured role"
			}
		}
	}
	if report.OK && pinErr == nil && protocolQualification.Qualified && ready {
		if catalogHealth.Supported && !catalogHealth.Healthy {
			receipt["promotion_error"] = fmt.Sprintf("catalog health check failed: %s", catalogHealth.Error)
		} else {
			checks, gateErr := verifyMCPRoles(ctx, candidate, roles)
			receipt["catalog_checks"] = checks
			if gateErr != nil {
				receipt["promotion_error"] = gateErr.Error()
			} else {
				var policy *api.MCPAccessPolicyExpectation
				if audit != nil {
					access := collectMCPAccessAudit(ctx, c, slug, cfg, roles, *audit)
					receipt["access_audit"] = access
					policy = access.PolicyExpectation
					if !access.OK {
						receipt["promotion_error"] = "reviewed MCP access policy drift or missing evidence blocks promotion"
						if code := jsonOut(writeJSON(receipt)); code != 0 {
							return code
						}
						return 1
					}
				}
				if smoke != nil && len(smoke.suite.Cases) > 0 {
					smokeCtx, smokeCancel := context.WithTimeout(ctx, 30*time.Second)
					smokeReport := runMCPSmokeGate(smokeCtx, candidate, token, smoke)
					smokeCancel()
					receipt["smoke_tests"] = smokeReport
					if !smokeReport.OK {
						receipt["promotion_error"] = "MCP smoke fixtures failed; candidate remains unpromoted"
						if code := jsonOut(writeJSON(receipt)); code != 0 {
							return code
						}
						return 1
					}
				}
				if smoke != nil && smoke.replay {
					replay, ok := runMCPReplayGate(ctx, endpoint, candidate, serving, token, smoke)
					receipt["replay"] = replay
					if !ok {
						receipt["promotion_error"] = mcpReplayGateError(replay)
						if code := jsonOut(writeJSON(receipt)); code != 0 {
							return code
						}
						return 1
					}
				}
				if smoke != nil && smoke.behavior != nil {
					behavior := smoke.behavior.receipt(id)
					d, stateErr := c.GetDeployment(ctx, id)
					if stateErr != nil || d.ID != id || d.Status != statusLive || d.TrafficPercent != 0 {
						behavior.Status, behavior.Code = "failed", "candidate_not_at_zero_traffic"
					} else {
						behavior = smoke.behavior.run(ctx, candidate, id)
					}
					receipt["behavior_checks"] = behavior
					if behavior.Status != "passed" {
						receipt["promotion_error"] = "MCP behavior checks failed; candidate remains unpromoted"
						if !jsonOutput {
							for _, result := range behavior.Results {
								if result.Status != mcphosting.BehaviorPassed {
									PrintWarn(osStderr, "MCP behavior check failed: %s", behaviorResultLine(result.Name, result.Code, result.Path))
								}
							}
							PrintWarn(osStderr, "Candidate %s was not promoted (%s).", id, behavior.Code)
						}
						if code := jsonOut(writeJSON(receipt)); code != 0 {
							return code
						}
						return 1
					}
					if !jsonOutput {
						PrintProgress(osStdout, "%d MCP behavior checks passed on candidate %s", behavior.Passed, id)
					}
				}
				_, err = c.PatchDeploymentTrafficIfServingWithMCPAccess(ctx, id, 100, serving, policy)
				if err != nil {
					receipt["promotion_error"] = err.Error()
				} else {
					receipt["promoted"] = true
					if checks := syncExternalOAuthGatewayPolicy(ctx, c, path, slug, cfg, token, audit); checks != nil {
						receipt["gateway_token_checks"] = checks
					}
				}
			}
		}
	}
	if code := jsonOut(writeJSON(receipt)); code != 0 {
		return code
	}
	if receipt["promoted"] != true {
		return 1
	}
	return 0
}
