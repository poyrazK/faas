package mcpmanagement

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Schema wiring is process-wide; the set of tool names and input types is
// fixed. Schemas contain no connection, consent or credential state.
var managementSchemaCache = mcp.NewSchemaCache()
var managementOutputSchemas sync.Map

func registeredToolOutputSchema(name string) *jsonschema.Schema {
	if saved, ok := managementOutputSchemas.Load(name); ok {
		return saved.(*jsonschema.Schema)
	}
	raw, err := json.Marshal(toolOutputSchema(name))
	if err != nil {
		panic(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		panic(err)
	}
	saved, _ := managementOutputSchemas.LoadOrStore(name, &schema)
	return saved.(*jsonschema.Schema)
}

// Schemas describe stable envelope fields while allowing additive native
// evidence. Nested diagnostic projections retain their existing versioned
// contracts; this does not pretend unknown evidence fields are fixed.
//
// A tool's output schema describes its successful result only. Errors are
// answered with isError and the recovery contract (toolErrorSchema), which
// clients do not validate against outputSchema; repeating that contract in
// every tool cost about 950 bytes per tool on every turn
// (ADR-20261103193000, amendment 2026-11-13). The contract is described once,
// in gregale://contracts/errors and docs/mcp.md.
func toolOutputSchema(name string) map[string]any {
	schema := toolResponseSchema(name, false)
	compactReleaseDiscovery(name, schema)
	omitSchemaDefaults(schema)
	return schema
}

// The Core release tools are always in agent context. Advertise their
// identities and continuations, and keep detailed evidence in result validation.
func compactReleaseDiscovery(name string, schema map[string]any) {
	var fields []string
	switch name {
	case openReleaseTool:
		fields = []string{"status", "source_url", "preview", "preview_choices", "choices", "next", "build_logs_next", "inspect_preview", "diagnose_failure"}
	case getGitHubPushReleaseTool:
		fields = []string{"status", "terminal", "repository", "commit_sha", "deployment_id", "build_id", "http_check", "ci_run", "rebuild_review"}
	case getDeploymentRebuildTool:
		fields = []string{"id", "status", "app", "deployment_id", "build_id", "observation", "release_action"}
	case getDeploymentCheckRetryTool:
		fields = []string{"retry_id", "deployment_id", "status", "run_url"}
	case previewReviewTool:
		fields = []string{"app", "diagnosis", "preview_review", "preview_failure_evidence", "preview_fix_handoff"}
	case previewInspectionTool:
		fields = []string{"root_slug", "deployment_id", "commit_sha", "pr_head_sha", "http_status", "body", "recheck"}
	case previewRequestEvidenceTool:
		fields = []string{"deployment_id", "request_id", "commit_sha", "http_status", "logs", "logs_status"}
	default:
		return
	}

	original := schema["properties"].(map[string]any)
	discovery := make(map[string]any, len(fields))
	for _, name := range fields {
		field := original[name].(map[string]any)
		if field["type"] == "object" || field["type"] == "array" {
			discovery[name] = map[string]any{"type": field["type"]}
		} else {
			discovery[name] = field
		}
	}
	schema["properties"] = discovery
}

func toolResponseSchema(name string, detailed bool) map[string]any {
	schema := toolSuccessSchema(name, detailed)
	raw, _ := json.Marshal(schema)
	defs := map[string]any{}
	hasVerification := bytes.Contains(raw, []byte("#/$defs/verification"))
	if hasVerification {
		defs["verification"] = verificationSchema(detailed)
	}
	if detailed && hasVerification || bytes.Contains(raw, []byte("#/$defs/recovery")) {
		if detailed {
			defs["recovery"] = recoverySchema()
		} else {
			// Keep the continuation shape in discovery. The full recovery
			// contract is available at gregale://contracts/errors.
			defs["recovery"] = map[string]any{"type": "object", "required": []string{"action"}}
		}
	}
	if len(defs) > 0 {
		schema["$defs"] = defs
	}
	return schema
}

// Omit JSON Schema defaults from discovery. In particular, additive fields
// remain allowed when additionalProperties is absent.
func omitSchemaDefaults(value any) {
	switch node := value.(type) {
	case map[string]any:
		if allows, _ := node["additionalProperties"].(bool); allows {
			delete(node, "additionalProperties")
		}
		if properties, ok := node["properties"].(map[string]any); ok && len(properties) == 0 {
			delete(node, "properties")
		}
		for _, child := range node {
			omitSchemaDefaults(child)
		}
	case []any:
		for _, child := range node {
			omitSchemaDefaults(child)
		}
	}
}

func toolSuccessSchema(name string, detailed bool) map[string]any {
	if name == "gregale_verify_application_response" {
		return applicationResponseSchema()
	}
	if name == "gregale_get_tool_connection" {
		return map[string]any{"type": "object", "required": []string{"grant_id", "app", "app_id", "version", "name", "state"}, "properties": map[string]any{"grant_id": map[string]any{"type": "string"}, "app": map[string]any{"type": "string"}, "app_id": map[string]any{"type": "string"}, "version": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "state": map[string]any{"type": "string", "enum": []string{"ready", "refresh_required", "refreshing", "reconnect_required"}}, "expires_at": map[string]any{"type": "string"}, "recovery_action": map[string]any{"type": "string"}}, "additionalProperties": false}
	}
	if toolsetOf[name] == ToolsetInvoke {
		return invocationOutputSchema()
	}
	if toolsetOf[name] == ToolsetRegistry {
		return toolRegistryOutputSchema(name)
	}
	if toolsetOf[name] == ToolsetBuildTools {
		return toolBuildingOutputSchema(name)
	}
	if toolsetOf[name] == ToolsetExecute {
		return executionOutputSchema(name)
	}
	props := map[string]any{}
	var required []string
	add := func(kind string, names ...string) {
		for _, n := range names {
			props[n] = map[string]any{"type": kind}
		}
	}
	switch {
	case name == openReleaseTool:
		required = []string{"status"}
		add("string", "status", "id", "app", "original_deployment_id", "source_url")
		add("object", "observation", "repair", "inspect_preview", "next", "build_logs_next", "diagnose_failure")
		props["preview_choices"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		add("boolean", "more")
		props["choices"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		props["preview"] = map[string]any{"type": "object",
			"required": []string{"parent_app", "parent_app_id", "preview_app", "preview_app_id", "pr_number", "deployment_id", "commit_sha", "status"},
			"properties": map[string]any{
				"deployment_id":   map[string]any{"type": "string"},
				"commit_sha":      map[string]any{"type": "string"},
				"status":          map[string]any{"type": "string"},
				"build_id":        map[string]any{"type": "string"},
				"build_status":    map[string]any{"type": "string"},
				"build_logs":      map[string]any{"type": "object"},
				"readiness":       map[string]any{"type": "string", "enum": []string{"pending", "ready", "failed", "superseded"}},
				"build_log_page":  map[string]any{"type": "object"},
				"verification":    map[string]any{"type": "object"},
				"failure_request": map[string]any{"type": "object"},
			}}
		if detailed {
			props["preview"].(map[string]any)["properties"].(map[string]any)["pr_head_sha"] = map[string]any{"type": "string"}
		}
	case name == planDeploymentRebuildTool || name == applyDeploymentRebuildTool || name == getDeploymentRebuildTool:
		required = []string{"id", "app", "original_deployment_id", "repository", "commit_sha", "source_root", "cache_mode", "traffic_percent", "status"}
		add("string", "id", "app", "original_deployment_id", "repository", "commit_sha", "source_root",
			"status", "cache_mode", "deployment_id", "deployment_status", "build_id", "build_status", "build_cache_status")
		add("integer", "traffic_percent")
		if detailed {
			add("string", "probe_path", "predecessor_deployment_id", "expires_at", "browser_check_spec")
			add("integer", "policy_revision")
			props["required_checks"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		}
		if name == getDeploymentRebuildTool {
			add("object", "promotion", "release_action")
			props["observation"] = map[string]any{"type": "object", "required": []string{"phase", "terminal"},
				"properties": map[string]any{"phase": map[string]any{"type": "string"}, "terminal": map[string]any{"type": "boolean"}}}
			required = append(required, "observation")
		}
	case name == listSandboxJobArtifactFilesTool:
		required = []string{"job_id", "files"}
		add("string", "job_id")
		add("integer", "next_offset")
		props["files"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"path", "size_bytes"},
			"properties": map[string]any{"path": map[string]any{"type": "string"}, "size_bytes": map[string]any{"type": "integer"}},
		}}
	case name == readSandboxJobPatchTool:
		required = []string{"job_id", "parent_job_id", "source_snapshot_id", "source_sha256", "files", "changed_files", "unsupported_files", "complete", "preview"}
		add("string", "job_id", "parent_job_id", "base_commit", "base_snapshot_id", "source_snapshot_id", "source_sha256", "patch")
		add("integer", "changed_files", "unsupported_files")
		add("boolean", "complete", "preview", "files_truncated", "patch_truncated")
		props["files"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"path", "change", "format"}, "properties": map[string]any{
				"path": map[string]any{"type": "string"}, "change": map[string]any{"type": "string"}, "format": map[string]any{"type": "string"},
			},
		}}
	case name == rerunSandboxJobFromWorkspaceTool:
		add("string", "id", "state", "sandbox_id", "rerun_of", "template_build_id", "idempotency_key")
		add("object", "source_snapshot")
		props["capture_pending"] = map[string]any{"type": "boolean", "const": true}
		return map[string]any{
			"type": "object", "properties": props,
			"anyOf": []any{
				map[string]any{"required": []string{"id", "state", "sandbox_id", "rerun_of", "source_snapshot"}},
				map[string]any{"required": []string{"capture_pending", "idempotency_key"}},
			},
		}
	case name == openSandboxJobDebugTool:
		required = []string{"job_id", "sandbox_id", "state", "expires_at", "max_command_seconds", "ready"}
		add("string", "job_id", "sandbox_id", "state", "expires_at", "snapshot_id", "template", "template_build_id", "workdir")
		add("integer", "max_command_seconds")
		add("boolean", "ready")
		add("object", "checkout", "problem")
	case name == compareSandboxJobsTool:
		required = []string{"before", "after", "setup_changes"}
		add("object", "junit")
		job := map[string]any{"type": "object", "required": []string{"job_id", "state", "source"}, "properties": map[string]any{
			"job_id": map[string]any{"type": "string"}, "state": map[string]any{"type": "string"}, "source": map[string]any{"type": "object"},
		}}
		props["before"], props["after"] = job, job
		props["setup_changes"] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"source", "template", "network"}}}
	case name == summarizeSandboxJobReportTool:
		required = []string{"job_id", "job_state", "path", "counts"}
		add("string", "job_id", "job_state", "path")
		add("integer", "exit_code", "signal")
		add("boolean", "truncated")
		counts := []string{"tests", "passed", "failed", "errors", "skipped"}
		countProps := map[string]any{}
		for _, count := range counts {
			countProps[count] = map[string]any{"type": "integer"}
		}
		props["counts"] = map[string]any{"type": "object", "required": counts, "properties": countProps}
		props["failures"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"name", "kind"},
			"properties": map[string]any{
				"name": map[string]any{"type": "string"}, "suite": map[string]any{"type": "string"}, "class": map[string]any{"type": "string"},
				"kind": map[string]any{"type": "string", "enum": []string{"failure", "error"}},
			},
		}}
	case name == readSandboxJobArtifactFileTool:
		required = []string{"job_id", "path", "size_bytes", "content", "truncated"}
		add("string", "job_id", "path", "content")
		add("integer", "size_bytes")
		add("boolean", "truncated")
	case name == postgresCapacityTool:
		required = []string{"app", "app_id", "scope", "database_id", "database", "status", "code", "detail", "next_action", "checked_at", "extra_instances", "pool_max", "additional_connections", "connection_budget"}
		add("string", "app", "app_id", "scope", "organization", "database_id", "database", "status", "code", "detail", "next_action", "checked_at")
		add("integer", "extra_instances", "pool_max", "additional_connections", "projected_connections", "projected_headroom_connections", "shortfall_connections")
		add("object", "connection_budget")
	case name == postgresIncidentTool:
		required = []string{"app", "app_id", "scope", "database_id", "database", "since", "checked_at", "status", "code", "detail", "next_action", "release", "health", "activity", "dependencies", "connection_budget"}
		add("string", "app", "app_id", "scope", "organization", "database_id", "database", "since", "checked_at", "status", "code", "detail", "next_action")
		add("object", "release", "health", "activity", "dependencies", "connection_budget")
	case name == postgresRestoreDrillsTool:
		required = []string{"source_database_id", "items"}
		add("string", "source_database_id", "next_cursor")
		props["items"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case name == postgresRestoreDrillCheckTool:
		required = []string{"source_database_id", "passed", "status", "code", "detail", "evaluated_at", "max_age_seconds"}
		add("string", "source_database_id", "code", "detail")
		add("boolean", "passed")
		add("number", "max_age_seconds", "check_age_seconds", "last_success_age_seconds")
		add("object", "latest_attempt", "last_success")
		props["status"] = map[string]any{"type": "string", "enum": []string{"passed", "missing", "stale", "pending", "failed", "unavailable"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == postgresRestoreDrillPlanTool:
		required = []string{"source_database_id", "status", "code", "detail", "evaluated_at", "copy_ttl_seconds", "billing", "next_action"}
		add("string", "source_database_id", "code", "detail", "expect_table", "billing", "next_action")
		add("integer", "copy_ttl_seconds")
		add("object", "restore_readiness", "branch_capacity")
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "blocked", "unknown"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["point_in_time"] = map[string]any{"type": "string", "format": "date-time"}
		props["command_args"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	case name == diagnosePostgresTool:
		required = []string{"healthy", "app", "app_id", "scope", "runtime_key", "database", "bindings", "serving_deployment_ids", "checks"}
		add("boolean", "healthy")
		add("string", "app", "app_id", "scope", "runtime_key", "deployment_id", "deployment_status", "release_status")
		add("object", "database")
		add("object", "latest_restore_drill", "latest_restore_drill_attempt")
		props["restore_readiness"] = map[string]any{
			"type": "object", "required": []string{"status", "code", "detail", "configured_window_seconds"},
			"properties": map[string]any{
				"status":                    map[string]any{"type": "string", "enum": []string{"available", "limited", "unknown", "unavailable"}},
				"code":                      map[string]any{"type": "string"},
				"detail":                    map[string]any{"type": "string"},
				"configured_window_seconds": map[string]any{"type": "integer"},
				"effective_window_seconds":  map[string]any{"type": "integer"},
				"range":                     map[string]any{"type": "object"},
				"observed_at":               map[string]any{"type": "string", "format": "date-time"},
			},
		}
		props["latest_restore_verification"] = map[string]any{
			"type": "object", "required": []string{"status", "code", "detail"},
			"properties": map[string]any{
				"status":             map[string]any{"type": "string", "enum": []string{"verified", "no_evidence", "unknown"}},
				"code":               map[string]any{"type": "string"},
				"detail":             map[string]any{"type": "string"},
				"point_in_time":      map[string]any{"type": "string", "format": "date-time"},
				"verified_at":        map[string]any{"type": "string", "format": "date-time"},
				"target_database_id": map[string]any{"type": "string"},
				"target_state":       map[string]any{"type": "string", "enum": []string{"provisioning", "ready", "updating", "deleting", "failed", "deleted"}},
			},
		}
		props["serving_deployment_ids"] = map[string]any{"type": []string{"array", "null"}, "items": map[string]any{"type": "string"}}
		for _, field := range []string{"bindings", "checks", "connectivity_probes"} {
			props[field] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		}
	case name == getPostgresMigrationStatusTool:
		required = []string{"schema_version", "run_id", "base_sha", "head_sha", "status", "runtime_checks", "schema_diff"}
		add("integer", "schema_version")
		add("string", "run_id", "base_sha", "head_sha", "status", "failed_step", "failed_log", "error_type")
		add("object", "runtime_checks")
		props["schema_diff"] = map[string]any{"type": []string{"array", "null"}, "items": map[string]any{"type": "object"}}
		for _, field := range []string{"base_migrations", "head_migrations"} {
			props[field] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		}
	case name == getPostgresMigrationPullRequestTool:
		required = []string{"app", "pr", "status"}
		add("string", "app", "base_sha", "head_sha", "status", "code")
		add("integer", "pr")
		props["run"] = toolSuccessSchema(getManagedPostgresMigrationRunTool, detailed)
		props["readiness"] = map[string]any{
			"type": "object", "required": []string{"passed", "status", "code"},
			"properties": map[string]any{
				"passed": map[string]any{"type": "boolean"},
				"status": map[string]any{"type": "string"},
				"code":   map[string]any{"type": "string"},
			},
		}
	case name == getManagedPostgresMigrationRunTool:
		required = []string{"run_id", "app_id", "source_database_id", "database_id", "status", "step", "base_sha", "head_sha", "created_at", "expires_at"}
		add("string", "run_id", "app_id", "source_database_id", "database_id", "status", "step", "base_sha", "head_sha", "created_at", "expires_at", "cleaned_at", "code", "sqlstate")
		add("object", "base_smoke", "head_smoke")
	case strings.HasPrefix(name, "gregale_plan_"):
		required = []string{"plan_id", "action", "expires_at"}
		add("string", "plan_id", "action", "account_id", "app", "app_id", "scope", "traffic_effect", "expires_at")
		if detailed {
			add("string", "reason")
			add("object", "operation", "source", "local_source", "env_change", "provision")
		}
		if name == planCanaryAdvanceTool {
			add("object", "comparison_advance")
		}
		if name == planCanaryAbortTool {
			add("object", "comparison_abort")
		}
		if name == "gregale_plan_rollback" {
			add("string", "comparison_id", "target_deployment_id", "expected_current_deployment_id", "rollback_verify_path")
			add("array", "rollback_checks")
		}
	case strings.HasPrefix(name, "gregale_apply_") || name == "gregale_promote_deployment":
		required = []string{"plan_id"}
		add("string", "plan_id")
		props["app"] = map[string]any{"type": []string{"string", "object"}}
		add("object", "deployment", "result")
		if name == applyCanaryAdvanceTool {
			add("object", "comparison_advance", "lookup")
			required = append(required, "comparison_advance", "lookup")
		}
		if name == applyCanaryAbortTool {
			add("object", "comparison_abort", "lookup")
			required = append(required, "comparison_abort", "lookup")
		}
		if name == "gregale_apply_rollback" {
			add("string", "comparison_id")
			add("object", "rollback_operation", "rollback_status", "serving_verification")
		}
	case strings.HasPrefix(name, "gregale_list_"):
		props["items"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		if detailed || paginationMode(name) == "" {
			add("integer", "total", "next_offset")
			add("string", "next_before", "next_cursor")
		}
	case name == "gregale_context":
		required = []string{"profile", "api_base", "read_only", "account", "capabilities", "toolsets"}
		add("object", "account", "request_access")
		add("boolean", "read_only")
		add("string", "profile", "api_base")
	case name == "gregale_create_source_upload":
		add("string", "upload_id", "upload_url", "method", "expires_at", "command", "next")
		add("integer", "max_bytes")
	case name == "gregale_verify_preview":
		required = []string{"root_slug", "commit_sha", "deployment_id", "http_status", "verified", "checked_at", "recheck"}
		add("string", "root_slug", "commit_sha", "deployment_id", "checked_at", "review_url", "checked_path")
		add("integer", "http_status")
		add("boolean", "verified")
		add("object", "recheck")
	case name == incidentRepairStatusTool:
		required = []string{"incident_id", "app", "status", "summary"}
		add("string", "incident_id", "app", "status", "summary", "required_access")
		add("object", "production", "next")
	case name == getComparisonDraftTool || name == verifyComparisonPreviewTool:
		required = []string{"comparison_id", "status", "lookup"}
		add("string", "comparison_id", "status", "pull_request_url", "preview", "deployment_id")
		add("object", "lookup", "verify", "plan", "verification", "production", "next", "rollout_plan", "abort_plan", "advance_plan")
	case name == productionPromotionVerifyTool:
		required = []string{"serving_verification"}
		add("object", "serving_verification", "resume_production_verification", "rollback_review", "incident_repair_status")
	case name == "gregale_get_rollback":
		add("object", "serving_verification")
		if detailed {
			add("string", "promotion_attempt_id", "comparison_id", "verification_path")
		}
	case name == previewReviewTool:
		add("object", "app", "diagnosis", "reproduction", "preview_review", "preview_failure_evidence", "preview_fix_handoff", "preview_fix_tracking", "preview_fix_verification", "preview_regression")
		add("string", "preview_fix_review_url", "preview_fix_comparison_url", "preview_fix_handoff_status")
		add("array", "preview_repair_workloads")
	case name == previewInspectionTool:
		required = []string{"root_slug", "commit_sha", "deployment_id", "pr_number", "method", "path", "http_status", "body", "body_truncated", "recheck"}
		add("string", "root_slug", "commit_sha", "deployment_id", "method", "path", "body", "pr_head_sha", "workload", "workload_app", "workload_app_id")
		add("integer", "http_status", "pr_number")
		add("boolean", "body_truncated")
		add("object", "recheck", "trace")
	case name == previewRequestEvidenceTool:
		required = []string{"app", "workload_app", "deployment_id", "request_id", "app_id", "workload_app_id", "trace_id", "commit_sha", "observed_at", "method", "http_status", "latency_ms", "logs", "logs_status", "logs_truncated"}
		add("string", "app", "workload_app", "deployment_id", "request_id", "app_id", "workload_app_id", "trace_id", "commit_sha", "observed_at", "method", "logs_status")
		add("integer", "http_status", "latency_ms")
		add("boolean", "logs_truncated")
		props["logs"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case name == verifyPreviewRouteTool || name == getPreviewRouteComparisonTool || name == checkStagedPreviewRouteTool:
		required = []string{"app_id", "workload_app_id", "before", "after", "recovered", "comparison_url"}
		add("string", "app_id", "workload_app_id", "comparison_url")
		add("object", "before", "after", "publication", "production")
		add("boolean", "recovered")
	case name == "gregale_request_preview":
		required = []string{"root_slug", "commit_sha", "deployment_id", "path", "http_status", "body", "body_truncated"}
		add("string", "root_slug", "commit_sha", "deployment_id", "path", "body")
		add("integer", "http_status")
		add("boolean", "body_truncated")
	case name == planPreviewBrowserRetryTool || name == applyPreviewBrowserRetryTool || name == getPreviewBrowserRetryTool:
		required = []string{"plan_id", "preview", "parent_app", "repository", "workflow", "commit_sha", "job", "workloads", "status", "expires_at", "next_attempt"}
		add("string", "plan_id", "preview", "parent_app", "repository", "workflow", "commit_sha", "status", "expires_at", "attempt_url")
		add("integer", "next_attempt")
		add("object", "job")
		props["workloads"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case name == "gregale_retry_preview_configuration":
		required = []string{"root_slug", "commit_sha", "status"}
		add("string", "root_slug", "commit_sha", "status")
	case name == trackPreviewFixTool:
		required = []string{"preview", "failed_deployment_id", "fix_commit_sha", "status", "tracking_url"}
		add("string", "preview", "failed_deployment_id", "fix_commit_sha", "fix_deployment_id", "status", "tracking_url", "publication_status", "github_check_url")
	case name == preparePreviewFixSubmissionTool:
		required = []string{"target", "fix_commit_sha", "submit_command"}
		add("object", "target")
		add("string", "fix_commit_sha", "submit_command")
	case name == continueFirstDeployTool:
		required = []string{"run_id", "account_id", "app", "environment", "status", "verified", "public_access_verified"}
		add("string", "run_id", "account_id", "app", "environment", "preview_url")
		add("boolean", "verified", "public_access_verified")
		add("object", "deployment", "verification", "cron_activation")
		if detailed {
			props["configuration_pending"] = map[string]any{"type": "string", "enum": []string{"postgres_changes", "manifest_settings", "crons"}}
			add("string", "install_command")
		}
		props["status"] = map[string]any{"type": "string", "enum": []string{"review_required", "applying", "pending", "configuration_pending", "configuration_failed", "deployment_failed", "response_failed", "verified"}}
		props["recovery"] = map[string]any{"$ref": "#/$defs/recovery"}
	case name == "gregale_get_plan" || name == "gregale_verify_plan":
		required = []string{"schema_version", "plan_id", "action", "status", "expires_at", "recovery"}
		add("string", "plan_id", "app", "action", "scope", "status", "expires_at")
		props["status"] = map[string]any{"type": "string", "enum": planStatuses}
		props["schema_version"] = map[string]any{"type": "integer", "const": 1}
		props["recovery"] = map[string]any{"$ref": "#/$defs/recovery"}
		if detailed {
			props["problem"] = toolErrorSchema()
		} else {
			props["problem"] = map[string]any{"type": "object", "required": []string{"schema_version", "code", "message", "recovery"}}
		}
		props["expires_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == "gregale_get_provision" || name == "gregale_cancel_provision":
		required = []string{"schema_version", "plan_id", "status", "recovery"}
		add("string", "plan_id", "operation_id", "status", "phase", "resource_id", "binding_id")
		add("object", "next", "result")
		props["schema_version"] = map[string]any{"type": "integer", "const": 1}
		props["problem"] = map[string]any{"anyOf": []any{toolErrorSchema(), map[string]any{"type": "null"}}}
		props["status"] = map[string]any{"type": "string", "enum": provisionStatuses}
		props["recovery"] = map[string]any{"$ref": "#/$defs/recovery"}
	case name == "gregale_preflight":
		required = []string{"app_id", "scope", "operation", "checked_at", "checks", "authorization_preview"}
		add("string", "app_id", "scope", "project_id", "environment_id", "operation", "basis", "limitations")
		props["operation"] = map[string]any{"type": "string", "enum": []string{"deploy", "restart", "scale", "env_change"}}
		props["checked_at"] = map[string]any{"type": "string", "format": "date-time"}
		add("object", "checks")
		props["authorization_preview"] = map[string]any{"type": []string{"object", "null"}}
	case name == "gregale_get_costs":
		required = []string{"app_id", "app_slug", "scope", "currency", "period_start", "period_end", "as_of", "known_usage_millicents", "meters", "scope_description", "bill_estimate_available", "missing_bill_components"}
		add("string", "app_id", "app_slug", "scope", "currency", "scope_description")
		for _, field := range []string{"period_start", "period_end", "as_of"} {
			props[field] = map[string]any{"type": "string", "format": "date-time"}
		}
		add("integer", "known_usage_millicents")
		props["bill_estimate_available"] = map[string]any{"type": "boolean", "const": false}
		props["meters"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"meter", "coverage", "quantity", "net_millicents", "allocations"}}}
		props["missing_bill_components"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	case name == "gregale_search_docs":
		required = []string{"query", "results", "retrieved_at", "next"}
		add("string", "query", "next")
		add("boolean", "stale")
		// A preview page has no url (the docs site does not serve it); the
		// agent reads it with gregale_get_docs_page instead.
		props["results"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"page", "title", "snippet"}}}
		props["retrieved_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == "gregale_get_docs_page":
		required = []string{"page", "title", "markdown", "headings", "retrieved_at"}
		add("string", "page", "title", "summary", "url", "section", "markdown", "next")
		add("boolean", "truncated", "stale")
		props["headings"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		props["retrieved_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == "gregale_get_app":
		required = []string{"id", "slug", "status"}
		add("string", "id", "slug", "type", "status", "url", "canonical_url")
		add("integer", "ram_mb", "cpu_millicores", "max_concurrency", "min_instances")
	case name == "gregale_get_deployment_check_policy":
		required = []string{"revision", "required_checks"}
		add("integer", "revision")
		props["required_checks"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	case name == getReleaseBuildLogsTool:
		required = []string{"app", "app_id", "deployment_id", "build_id", "source", "items", "truncated"}
		add("string", "app", "app_id", "deployment_id", "build_id", "commit_sha", "source")
		add("boolean", "truncated")
		props["items"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case name == getGitHubPushReleaseTool:
		required = []string{"app", "app_id", "repository", "commit_sha", "branch", "status", "terminal", "message"}
		add("string", "app", "app_id", "repository", "commit_sha", "branch", "status", "message", "delivery_status",
			"skip_reason", "deployment_id", "deployment_status", "build_id", "build_status")
		add("boolean", "terminal")
		props["deployment_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["http_check"] = map[string]any{"type": "object", "required": []string{"deployment_id", "path", "http_status"},
			"properties": map[string]any{"deployment_id": map[string]string{"type": "string"}, "path": map[string]string{"type": "string"},
				"http_status": map[string]string{"type": "integer"}}}
		run := map[string]any{"type": "object", "required": []string{"id", "attempt", "status", "url"}}
		if detailed {
			run["properties"] = map[string]any{
				"id": map[string]string{"type": "string"}, "attempt": map[string]string{"type": "string"},
				"status": map[string]string{"type": "string"}, "workflow": map[string]string{"type": "string"},
				"conclusion": map[string]string{"type": "string"}, "url": map[string]string{"type": "string"},
			}
		}
		props["actions_run"], props["ci_run"] = run, run
		props["rebuild_review"] = map[string]any{"type": "object", "required": []string{"arguments", "cli_command"},
			"properties": map[string]any{"tool": map[string]string{"type": "string"}, "cli_command": map[string]string{"type": "string"},
				"arguments": map[string]any{"type": "object", "required": []string{"app", "deployment_id", "build_id", "commit_sha", "cache_mode"}}}}
	case name == planDeploymentCheckRetryTool || name == applyDeploymentCheckRetryTool || name == getDeploymentCheckRetryTool:
		required = []string{"retry_id", "app", "deployment_id", "selector", "policy_revision", "run_id", "job_id", "attempt", "status"}
		add("string", "retry_id", "app", "deployment_id", "selector", "run_id", "job_id", "status", "run_url", "attempt_url", "reason")
		add("integer", "policy_revision", "attempt", "observed_attempt")
	case name == "gregale_get_deployment":
		required = []string{"id", "app_id", "status"}
		add("string", "id", "app_id", "status", "scope", "kind")
		add("integer", "traffic_percent")
		add("object", "release_evidence", "release_action")
		add("object", "failure_evidence", "build_logs", "next")
		add("string", "build_logs_status")
	case name == releaseDiffTool:
		required = []string{"app", "scope", "deployment_id", "against", "summary", "config", "dependencies", "runtime", "details_truncated"}
		add("string", "app", "scope", "deployment_id", "against", "summary", "package_name")
		add("object", "config", "dependencies")
		props["runtime"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"field"}}}
		add("boolean", "code_changed", "image_changed", "release_command_changed", "details_truncated")
	case name == "gregale_get_release_review":
		required = []string{"project", "environment", "workspace", "activation_id", "activated_at", "through", "review_path", "sources", "events", "page_counts"}
		add("string", "project", "environment", "workspace", "activation_id", "review_path", "review_url", "change_kind", "workload")
		add("boolean", "config_details_truncated")
		add("object", "page_counts", "environment_config", "feature_flags", "gateway_policy", "sealed_variables", "workload_config", "workload_config_adoption", "effective_config")
		for _, field := range []string{"activated_at", "through"} {
			props[field] = map[string]any{"type": "string", "format": "date-time"}
		}
		props["sources"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"kind", "coverage"}}}
		props["events"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"id", "kind", "recorded_at"}}}
		props["next_arguments"] = map[string]any{"type": "object", "required": []string{"review_url", "before"}}
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": true}
	if len(required) != 0 {
		schema["required"] = required
	}
	strengthenResultSchema(name, schema, detailed)
	return schema
}

func toolIdempotent(name string, readOnly bool) bool {
	if name == applyDeploymentCheckRetryTool || name == applyDeploymentRebuildTool || name == publishRepairDraftTool {
		return true
	}
	if name == revalidateRepairPatchTool {
		return true
	}
	if name == productionPromotionVerifyTool || name == trackPreviewFixTool || name == verifyComparisonPreviewTool {
		return true
	}
	if name == "gregale_plan_task_tool_deploy" || name == "gregale_plan_task_tool_recovery" {
		return true // Read-only reviews create no durable plan or release state.
	}
	if name == "gregale_prepare_uploaded_task_tool_deploy" || name == "gregale_check_uploaded_task_tool_deploy" {
		return true
	}
	if name == "gregale_start_job" || name == "gregale_cancel_job_run" {
		return true // Caller-stable dispatch key, or native repeat-safe cancellation.
	}
	switch name {
	case "gregale_close_sandbox", "gregale_kill_sandbox_command", "gregale_close_sandbox_port", "gregale_remove_sandbox_file", "gregale_write_sandbox_file", "gregale_update_sandbox":
		return true // Repeating the call leaves the session as the first left it.
	}
	if strings.HasPrefix(name, "gregale_plan_") || name == "gregale_request_secret" || name == "gregale_create_source_upload" {
		return false
	}
	return readOnly || strings.HasPrefix(name, "gregale_apply_") || name == "gregale_promote_deployment" || name == "gregale_check_domain"
}

// Native result DTOs keep their existing fields while every apply result also
// identifies the MCP plan, including receipts written by older bridges.
func bindToolPlanID(name string, args any, data json.RawMessage) (json.RawMessage, error) {
	if name == "gregale_apply_task_tool_retire" {
		return bindTaskRetirementReceipt(args, data)
	}
	if name == "gregale_apply_task_tool_quarantine" {
		return bindTaskQuarantineReceipt(args, data)
	}
	if name == "gregale_apply_task_tool_restore" {
		return bindTaskRestoreReceipt(args, data)
	}
	if name == "gregale_apply_task_tool_deploy" {
		return bindTaskExecutionReceipt(args, data)
	}
	if !isApplyTool(name) {
		return data, nil
	}
	var lookup planLookupArgs
	raw, _ := json.Marshal(args)
	if json.Unmarshal(raw, &lookup) != nil || lookup.PlanID == "" {
		return nil, invalid("invalid_response", "apply result has no plan identity")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, invalid("invalid_response", "apply result must be an object")
	}
	if raw, ok := fields["plan_id"]; ok {
		var id string
		if json.Unmarshal(raw, &id) != nil || id != lookup.PlanID {
			return nil, invalid("invalid_response", "apply result plan identity mismatch")
		}
		return data, nil
	}
	fields["plan_id"], _ = json.Marshal(lookup.PlanID)
	result, err := json.Marshal(fields)
	if err != nil || len(result) > maxResultBytes {
		return nil, invalid("response_too_large", "apply result exceeds the MCP output bound")
	}
	return result, nil
}

func validateToolEnvelope(name string, data json.RawMessage) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return invalid("invalid_response", "tool output must be an object")
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return invalid("invalid_response", "invalid tool output")
	}
	root := toolResponseSchema(name, true)
	if err := validateSchemaValue(root, value, root); err != nil {
		return invalid("invalid_response", "tool output differs from its schema: "+err.Error())
	}
	return nil
}
