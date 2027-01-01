package mcpmanagement

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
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
	if !compactReleaseDiscovery(name, schema) && toolsetOf[name] == ToolsetCore {
		compactCoreDiscovery(name, schema)
	}
	omitSchemaDefaults(schema)
	return schema
}

// The Core release tools are always in agent context. Advertise their
// identities and continuations, and keep detailed evidence in result validation.
func compactReleaseDiscovery(name string, schema map[string]any) bool {
	var fields []string
	switch name {
	case openReleaseTool:
		fields = []string{"status", "source_url", "preview", "preview_choices", "choices", "next", "next_action", "build_logs_next", "inspect_preview", "diagnose_failure"}
	case getGitHubPushReleaseTool:
		fields = []string{"status", "terminal", "repository", "commit_sha", "deployment_id", "build_id", "http_check", "ci_run", "rebuild_review", "current_production"}
	case verifyGitHubPushReleaseTool:
		fields = []string{"status", "commit_sha", "deployment_id", "current_production", "production_proof"}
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
		return false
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
	return true
}

// Core discovery keeps required fields and the identifiers and continuations
// used to resume work. The complete contract still validates every response.
func compactCoreDiscovery(tool string, schema map[string]any) {
	// Clients use these fields to discover workflows and interpret partial
	// results. Keep them local to each tool to avoid expanding every listing.
	var fields []string
	switch tool {
	case "gregale_context":
		fields = []string{"workflow_tools", "workflow_next", "access", "server_version"}
	case "gregale_get_health":
		fields = []string{"triage", "serving_deployment_ids", "routes"}
	case "gregale_get_logs":
		fields = []string{"source", "truncated", "items"}
	}
	properties, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]string)
	strict := schema["additionalProperties"] == false
	for name, value := range properties {
		if !strict && !slices.Contains(required, name) && !coreContinuationField(name) && !slices.Contains(fields, name) {
			delete(properties, name)
			continue
		}
		field, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if kind := field["type"]; kind == "object" || kind == "array" {
			properties[name] = map[string]any{"type": kind}
		} else if field["$ref"] == "#/$defs/verification" {
			properties[name] = map[string]any{"type": "object"}
		}
	}
	if defs, ok := schema["$defs"]; ok {
		delete(schema, "$defs")
		raw, _ := json.Marshal(schema)
		if bytes.Contains(raw, []byte("#/$defs/")) {
			schema["$defs"] = defs
		}
	}
}

func coreContinuationField(name string) bool {
	switch name {
	case "id", "app", "app_id", "plan_id", "operation_id", "request_id", "deployment_id", "build_id", "commit_sha",
		"status", "terminal", "next", "next_action", "next_arguments", "recovery", "verification",
		"activation", "production", "quota", "secret_entry", "missing_keys", "review_token", "review_expires_at":
		return true
	}
	return false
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
	// A single reference to a top-level recovery or verification field
	// costs more than its inline definition. Keep shared and nested references
	// intact, and never rewrite the detailed schemas used to validate results.
	if !detailed && len(defs) != 0 {
		props, _ := schema["properties"].(map[string]any)
		for field, definition := range defs {
			property, _ := props[field].(map[string]any)
			ref := "#/$defs/" + field
			if len(property) == 1 && property["$ref"] == ref && bytes.Count(raw, []byte(ref)) == 1 {
				props[field] = definition
				delete(defs, field)
			}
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
	if name == applicationResponseTool {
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
	case name == listProjectServicesTool:
		required = []string{"project", "services"}
		add("string", "project")
		props["services"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"service", "app"},
			"properties": map[string]any{"service": map[string]any{"type": "string"}, "app": map[string]any{"type": "string"}},
		}}
	case name == openReleaseTool:
		required = []string{"status"}
		add("string", "status", "id", "app", "original_deployment_id", "source_url", "next_action")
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
	case name == "gregale_check_environment_plan":
		props["postgres_schema"] = map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"checked_at", "manifest_sha256", "status", "code", "databases"},
			"properties": map[string]any{
				"checked_at":      map[string]any{"type": "string", "format": "date-time"},
				"manifest_sha256": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"},
				"status":          map[string]any{"enum": []string{"match", "drift", "unknown"}},
				"code":            map[string]any{"type": "string"},
				"databases": map[string]any{"type": "array", "items": map[string]any{
					"type": "object", "additionalProperties": false, "required": []string{"database_id", "status", "code"},
					"properties": map[string]any{
						"database_id": map[string]any{"type": "string", "format": "uuid"},
						"status":      map[string]any{"enum": []string{"match", "drift", "unknown"}},
						"code":        map[string]any{"type": "string"},
					},
				}},
			},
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
	case name == postgresWriterEvidenceTool:
		required = []string{"project", "from_environment", "to_environment", "selection", "status", "code", "next_step", "retryable"}
		add("string", "project", "from_environment", "to_environment", "status", "code", "next_step", "rehearsal_base_sha", "rehearsal_head_sha")
		add("boolean", "retryable")
		props["selection"] = writerEvidenceSelectionSchema(false)
		props["manifest"] = writerEvidenceSelectionSchema(true)
		props["source"] = writerEvidenceReleaseSchema(false)
		props["destination"] = writerEvidenceReleaseSchema(false)
	case name == postgresPromotionTimelineTool:
		required = []string{"promotion_id", "project_id", "project", "environment_id", "environment", "from_environment", "scope", "checked_at", "sources", "events"}
		add("string", "promotion_id", "project_id", "project", "environment_id", "environment", "from_environment", "scope", "checked_at",
			"database_id", "previous_release_id", "target_release_id")
		add("object", "before", "after", "sources")
		props["snapshot"] = map[string]any{
			"type": "object", "required": []string{"status", "code"},
			"properties": map[string]any{
				"status":         map[string]any{"enum": []string{"saved", "pending", "not_recorded", "expired", "unavailable"}},
				"code":           map[string]any{"type": "string"},
				"schema_version": map[string]any{"type": "integer"},
				"saved_at":       map[string]any{"type": "string", "format": "date-time"},
				"expires_at":     map[string]any{"type": "string", "format": "date-time"},
			},
		}
		props["events"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"at", "kind", "source", "phase"},
			"properties": map[string]any{
				"at":           map[string]any{"type": "string", "format": "date-time"},
				"kind":         map[string]any{"type": "string"},
				"source":       map[string]any{"enum": []string{"promotion", "comparison", "compute_activity"}},
				"phase":        map[string]any{"enum": []string{"before", "rollout", "after", "outside"}},
				"likely_cause": map[string]any{"type": "string"},
			},
		}}
	case name == postgresPromotionVerificationTool:
		required = []string{"promotion_id", "project_id", "project", "environment_id", "environment", "from_environment", "status", "code", "thresholds", "checked_at"}
		add("string", "promotion_id", "project_id", "project", "environment_id", "environment", "from_environment",
			"previous_release_id", "target_release_id", "database_id", "code", "checked_at", "retry_at", "captured_at", "expires_at")
		props["status"] = map[string]any{"enum": []string{"passed", "regressed", "pending", "inconclusive"}}
		add("object", "thresholds", "follow_up")
		props["explanation"] = map[string]any{
			"type": "object", "required": []string{"scope", "before_coverage_percent", "after_coverage_percent", "matching_query_count", "queries"},
			"properties": map[string]any{
				"scope":                                 map[string]any{"const": "database_wide"},
				"before_coverage_percent":               map[string]any{"type": "number"},
				"after_coverage_percent":                map[string]any{"type": "number"},
				"matching_query_count":                  map[string]any{"type": "integer"},
				"largest_added_execution_ms_per_minute": map[string]any{"type": "number"},
				"queries": map[string]any{"type": "array", "maxItems": api.PostgresPromotionVerificationQueryLimit, "items": map[string]any{
					"type":     "object",
					"required": []string{"query_id", "before", "after", "latency_increase_percent", "added_execution_ms_per_minute"},
					"properties": map[string]any{
						"query_id":                      map[string]any{"type": "string"},
						"before":                        map[string]any{"type": "object"},
						"after":                         map[string]any{"type": "object"},
						"latency_increase_percent":      map[string]any{"type": "number"},
						"added_execution_ms_per_minute": map[string]any{"type": "number"},
					},
				}},
			},
		}
	case name == postgresSessionTool:
		required = []string{"database_id", "state", "lookup"}
		props["database_id"] = map[string]any{"type": "string", "format": "uuid"}
		props["state"] = map[string]any{"enum": []string{"available", "parked", "unavailable"}}
		props["lookup"] = map[string]any{
			"type": "object", "required": []string{"pid", "status"},
			"properties": map[string]any{
				"pid":        map[string]any{"type": "integer", "minimum": 1},
				"status":     map[string]any{"enum": []string{"found", "gone", "pid_reused", "parked", "unavailable"}},
				"sampled_at": map[string]any{"type": "string", "format": "date-time"},
				"session": map[string]any{
					"type": "object", "required": []string{"pid", "state", "transaction_age_ms"},
					"properties": map[string]any{
						"pid":                map[string]any{"type": "integer", "minimum": 1},
						"state":              map[string]any{"type": "string"},
						"transaction_age_ms": map[string]any{"type": "integer", "minimum": 0},
						"application_name":   map[string]any{"type": "string"},
						"wait_event_type":    map[string]any{"type": "string"},
						"wait_event":         map[string]any{"type": "string"},
						"backend_start":      map[string]any{"type": "string", "format": "date-time"},
					},
				},
			},
		}
	case name == postgresIncidentTool:
		required = []string{"app", "app_id", "scope", "database_id", "database", "since", "checked_at", "status", "code", "detail", "next_action", "release", "health", "activity", "dependencies", "connection_budget"}
		add("string", "app", "app_id", "scope", "organization", "database_id", "database", "since", "checked_at", "status", "code", "detail", "next_action")
		add("object", "release", "health", "activity", "dependencies", "connection_budget")
		pidList := map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}}
		props["live_pressure"] = map[string]any{
			"type": "object", "required": []string{"status", "code"},
			"properties": map[string]any{
				"status":     map[string]any{"enum": []string{"observed", "parked", "unavailable"}},
				"code":       map[string]any{"type": "string"},
				"path":       map[string]any{"type": "string"},
				"sampled_at": map[string]any{"type": "string", "format": "date-time"},
				"connections": map[string]any{
					"type": "object", "required": []string{"scope", "in_use", "limit"},
					"properties": map[string]any{
						"scope":  map[string]any{"const": "primary_instance"},
						"in_use": map[string]any{"type": "integer", "minimum": 0},
						"limit":  map[string]any{"type": "integer", "minimum": 1},
					},
				},
				"transactions": map[string]any{
					"type": "object", "required": []string{"scope", "lock_waits", "idle_in_transaction"},
					"properties": map[string]any{
						"scope":                      map[string]any{"const": "database_wide"},
						"lock_waits":                 map[string]any{"type": "integer", "minimum": 0},
						"idle_in_transaction":        map[string]any{"type": "integer", "minimum": 0},
						"oldest_idle_transaction_ms": map[string]any{"type": "integer", "minimum": 0},
					},
				},
				"lock_finding": map[string]any{
					"type": "object", "required": []string{"code", "detail", "sampled_at", "evidence_refs", "next_action", "next_action_detail"},
					"properties": map[string]any{
						"code":       map[string]any{"const": "lock_waits_observed"},
						"detail":     map[string]any{"type": "string"},
						"sampled_at": map[string]any{"type": "string", "format": "date-time"},
						"evidence_refs": map[string]any{
							"type": "array", "items": map[string]any{"type": "string"},
						},
						"next_action":        map[string]any{"enum": []string{"collect_lock_details", "inspect_root_blocker", "resample_lock_details"}},
						"next_action_detail": map[string]any{"type": "string"},
						"follow_up": map[string]any{
							"type": "object", "required": []string{"tool", "arguments"},
							"properties": map[string]any{
								"tool": map[string]any{"enum": []string{postgresIncidentTool, postgresSessionTool}},
								"arguments": map[string]any{
									"type": "object", "required": []string{"app", "database"},
									"oneOf": []map[string]any{{"required": []string{"lock_details"}}, {"required": []string{"pid", "backend_start"}}},
									"properties": map[string]any{
										"app":           map[string]any{"type": "string"},
										"project":       map[string]any{"type": "string"},
										"environment":   map[string]any{"type": "string"},
										"database":      map[string]any{"type": "string", "format": "uuid"},
										"since":         map[string]any{"type": "string"},
										"lock_details":  map[string]any{"const": true},
										"pid":           map[string]any{"type": "integer", "minimum": 1},
										"backend_start": map[string]any{"type": "string", "format": "date-time"},
									},
								},
							},
						},
					},
				},
				"lock_details": map[string]any{
					"type": "object", "required": []string{"total_waiters", "sampled_waiters", "truncated", "blocker_limit_reached", "blockers", "root_blockers", "unresolved_waiters"},
					"properties": map[string]any{
						"total_waiters":                      map[string]any{"type": "integer", "minimum": 0},
						"sampled_waiters":                    map[string]any{"type": "integer", "minimum": 0},
						"truncated":                          map[string]any{"type": "boolean"},
						"blocker_limit_reached":              map[string]any{"type": "boolean"},
						"prepared_transaction_waiter_pids":   pidList,
						"waiter_pids_without_known_blockers": pidList,
						"root_blockers": map[string]any{
							"type": "array", "items": map[string]any{
								"type": "object", "required": []string{"pid", "waiter_pids", "example_chain"},
								"properties": map[string]any{
									"pid":           map[string]any{"type": "integer", "minimum": 1},
									"waiter_pids":   pidList,
									"example_chain": pidList,
								},
							},
						},
						"unresolved_waiters": map[string]any{
							"type": "array", "items": map[string]any{
								"type": "object", "required": []string{"waiter_pid", "reasons"},
								"properties": map[string]any{
									"waiter_pid": map[string]any{"type": "integer", "minimum": 1},
									"reasons": map[string]any{
										"type": "array", "items": map[string]any{
											"enum": []string{"blocker_limit_reached", "cycle", "missing_blocker_evidence", "prepared_transaction"},
										},
									},
								},
							},
						},
						"blockers": map[string]any{
							"type": "array", "items": map[string]any{
								"type": "object", "required": []string{"pid", "waiter_pids", "session"},
								"properties": map[string]any{
									"pid":         map[string]any{"type": "integer", "minimum": 1},
									"waiter_pids": pidList,
									"session": map[string]any{
										"type": "object", "required": []string{"status"},
										"properties": map[string]any{
											"status":             map[string]any{"enum": []string{"observed", "unavailable"}},
											"state":              map[string]any{"type": "string"},
											"transaction_age_ms": map[string]any{"type": "integer", "minimum": 0},
											"waiting_on_lock":    map[string]any{"type": "boolean"},
											"application_name":   map[string]any{"type": "string", "maxLength": 64, "description": "Client-reported application name from the same sample."},
											"wait_event_type":    map[string]any{"type": "string", "maxLength": 64},
											"wait_event":         map[string]any{"type": "string", "maxLength": 64},
											"backend_start":      map[string]any{"type": "string", "format": "date-time"},
										},
									},
								},
							},
						},
					},
				},
			},
		}
		props["promotion_queries"] = map[string]any{
			"type":     "object",
			"required": []string{"scope", "status", "code"},
			"properties": map[string]any{
				"scope":           map[string]any{"const": "database_wide"},
				"promotion_id":    map[string]any{"type": "string", "format": "uuid"},
				"status":          map[string]any{"enum": []string{"compared", "insufficient_evidence"}},
				"code":            map[string]any{"type": "string"},
				"retry_at":        map[string]any{"type": "string", "format": "date-time"},
				"retry_arguments": map[string]any{"type": "object"},
				"capture":         map[string]any{"type": "object"},
			},
		}
	case name == postgresRestoreDrillsTool:
		required = []string{"source_database_id", "items"}
		add("string", "source_database_id", "next_cursor")
		props["items"] = map[string]any{"type": "array", "items": postgresRestoreDrillEvidenceSchema()}
	case name == postgresRestoreDrillCheckTool:
		required = []string{"source_database_id", "passed", "status", "code", "detail", "evaluated_at", "max_age_seconds"}
		add("string", "source_database_id", "code", "detail")
		add("boolean", "passed", "require_scheduled_checks")
		props["schedule_revision"] = map[string]any{"type": "string", "format": "uuid"}
		props["expected_schedule_revision"] = map[string]any{"type": "string", "format": "uuid"}
		props["observed_schedule_revision"] = map[string]any{"type": "string", "description": "Revision from the evidence read. Empty when the read identifies no schedule revision."}
		props["run_now_command_args"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["verify_command_args"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		add("number", "max_age_seconds", "check_age_seconds", "last_success_age_seconds")
		props["latest_attempt"] = postgresRestoreDrillEvidenceSchema()
		props["last_success"] = postgresRestoreDrillEvidenceSchema()
		props["status"] = map[string]any{"type": "string", "enum": []string{"passed", "missing", "stale", "pending", "failed", "unavailable", "blocked"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == environmentPromotionStatusTool:
		props["postgres_writer"] = environmentPromotionGateStatusSchema(false)
		props["postgres_schema"] = environmentPromotionGateStatusSchema(true)
		props["postgres_next_gate"] = map[string]any{"enum": []string{"schema", "writer"}}
		props["backup_check_follow_up"] = postgresBackupFollowUpSchema("check_environment_backups")
		props["backup_receipt"] = map[string]any{
			"type": "object", "required": []string{"environment_id", "policy", "status", "evaluated_at", "databases"},
			"properties": map[string]any{
				"environment_id": map[string]any{"type": "string"},
				"policy": map[string]any{
					"type": "object", "required": []string{"revision", "max_age_seconds"},
					"properties": map[string]any{"revision": map[string]any{"type": "integer"}, "max_age_seconds": map[string]any{"type": "integer"}},
				},
				"status":       map[string]any{"type": "string", "enum": []string{"ready", "not_applicable"}},
				"evaluated_at": map[string]any{"type": "string", "format": "date-time"},
				"databases": map[string]any{"type": "array", "items": map[string]any{
					"type": "object", "required": []string{"verification", "bindings"},
					"properties": map[string]any{
						"verification": postgresBackupReceiptSchema(),
						"bindings":     map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
						"action":       postgresRecoveryActionSchema(),
					},
				}},
			},
		}
	case name == environmentBackupCoverageTool:
		required = []string{"items", "observed_at", "counts", "coverage_complete"}
		add("boolean", "coverage_complete")
		add("string", "next_cursor")
		props["observed_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["counts"] = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer", "minimum": 0}}
		row := map[string]any{
			"project":         map[string]any{"type": "string"},
			"project_id":      map[string]any{"type": "string", "format": "uuid"},
			"environment":     map[string]any{"type": "string"},
			"environment_id":  map[string]any{"type": "string", "format": "uuid"},
			"policy_revision": map[string]any{"type": "integer", "minimum": 0},
			"status": map[string]any{"type": "string", "enum": []string{
				"healthy", "warning", "expired", "blocked", "not_applicable", "unmonitored", "overdue", "unknown",
			}},
			"reason":    map[string]any{"type": "string"},
			"workloads": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			"follow_up": map[string]any{"type": "object", "required": []string{"code", "command_args"},
				"properties": map[string]any{
					"code":         map[string]any{"type": "string", "enum": []string{"inspect_environment_backup_policy", "check_environment_backups"}},
					"command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"mcp_tool":     map[string]any{"type": "string", "enum": []string{environmentBackupCheckTool}},
					"mcp_args": map[string]any{"type": "object", "required": []string{"project", "environment"},
						"properties": map[string]any{
							"project":     map[string]any{"type": "string"},
							"environment": map[string]any{"type": "string"},
						},
					},
				},
			},
		}
		for _, name := range []string{"last_attempted_at", "last_successful_check_at", "next_check_at", "fresh_until"} {
			row[name] = map[string]any{"type": "string", "format": "date-time"}
		}
		props["items"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "properties": row,
			"required": []string{"project", "project_id", "environment", "environment_id", "policy_revision", "status", "reason", "workloads", "follow_up"},
		}}
	case name == environmentBackupAlertsTool:
		required = []string{"items", "coverage_complete"}
		add("boolean", "coverage_complete")
		add("string", "next_cursor")
		props["items"] = map[string]any{"type": "array", "items": map[string]any{
			"type":     "object",
			"required": []string{"project", "project_id", "environment", "environment_id", "status", "fresh_until", "evaluated_at", "workloads", "follow_up"},
			"properties": map[string]any{
				"project":                map[string]any{"type": "string"},
				"project_id":             map[string]any{"type": "string", "format": "uuid"},
				"environment":            map[string]any{"type": "string"},
				"environment_id":         map[string]any{"type": "string", "format": "uuid"},
				"status":                 map[string]any{"type": "string", "enum": []string{"warning", "expired"}},
				"fresh_until":            map[string]any{"type": "string", "format": "date-time"},
				"evaluated_at":           map[string]any{"type": "string", "format": "date-time"},
				"workloads":              map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"backup_check_follow_up": postgresBackupFollowUpSchema("check_environment_backups"),
				"completion_forecasts": map[string]any{"type": "array", "items": map[string]any{
					"type":     "object",
					"required": []string{"database_id", "database_name", "fresh_until", "next_run_at", "verify_after_delivery", "forecast"},
					"properties": map[string]any{
						"database_id":           map[string]any{"type": "string", "format": "uuid"},
						"database_name":         map[string]any{"type": "string"},
						"fresh_until":           map[string]any{"type": "string", "format": "date-time"},
						"next_run_at":           map[string]any{"type": "string", "format": "date-time"},
						"verify_after_delivery": map[string]any{"type": "boolean"},
						"forecast":              postgresBackupCompletionForecastSchema(),
					},
				}},
				"follow_up": map[string]any{"type": "object", "required": []string{"code", "command_args"},
					"properties": map[string]any{
						"code":         map[string]any{"type": "string", "enum": []string{"check_environment_backups", "plan_at_risk_backup_refresh_batch"}},
						"command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"mcp_tool":     map[string]any{"type": "string", "enum": []string{environmentBackupCheckTool, planEnvironmentBackupBatchTool}},
						"mcp_args": map[string]any{"type": "object", "required": []string{"project", "environment"},
							"properties": map[string]any{
								"project":         map[string]any{"type": "string"},
								"environment":     map[string]any{"type": "string"},
								"include_at_risk": map[string]any{"type": "boolean"},
							},
						},
					},
				},
			},
		}}
	case name == projectBackupScheduleHistoryTool || name == projectBackupScheduleIssuesTool:
		required = []string{"project", "project_id", "items", "coverage_complete"}
		add("string", "project", "next_cursor")
		add("boolean", "coverage_complete")
		identifier := map[string]any{"type": "string", "format": "uuid"}
		text := map[string]any{"type": "string"}
		props["project_id"] = identifier
		item := map[string]any{
			"type": "object",
			"required": []string{"plan_id", "database_id", "database", "previous_daily_at_utc", "daily_at_utc", "applied_at",
				"revision_status", "first_run_status", "headroom_gate", "scope", "environments", "first_run"},
			"properties": map[string]any{
				"plan_id": identifier, "database_id": identifier, "database": text,
				"previous_daily_at_utc": text, "daily_at_utc": text,
				"applied_at":        map[string]any{"type": "string", "format": "date-time"},
				"schedule_revision": identifier,
				"revision_status": map[string]any{"type": "string", "enum": []api.BackupScheduleRevisionStatus{
					api.BackupScheduleRevisionActive, api.BackupScheduleRevisionReplaced, api.BackupScheduleRevisionDisabled, api.BackupScheduleRevisionUnknown,
				}},
				"first_run_status": text,
				"headroom_gate": map[string]any{"type": "string", "enum": []api.BackupScheduleHeadroomGate{
					api.BackupScheduleHeadroomPassed, api.BackupScheduleHeadroomPending, api.BackupScheduleHeadroomFailed, api.BackupScheduleHeadroomUnavailable,
				}},
				"error_code": text, "scope": text,
				"reviewed_environment_ids": map[string]any{"type": "array", "items": identifier},
				"environments": map[string]any{"type": "array", "items": map[string]any{
					"type": "object", "required": []string{"environment", "environment_id", "workloads"},
					"properties": map[string]any{
						"environment": text, "environment_id": identifier,
						"workloads": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					},
				}},
				"first_run": map[string]any{
					"type": "object", "required": []string{"api_path", "command_args"},
					"properties": map[string]any{"api_path": text, "command_args": map[string]any{"type": "array", "items": text}},
				},
			},
		}
		if name == projectBackupScheduleIssuesTool {
			props["promotion_recovery"] = map[string]any{
				"type": "object", "required": []string{"promotion_plan_id", "environment", "environment_id", "next_steps", "fallback"},
				"properties": map[string]any{
					"promotion_plan_id": text, "environment": text, "environment_id": identifier, "fallback": recoverySchema(),
					"next_steps": map[string]any{"type": "array", "items": map[string]any{
						"type": "object", "required": []string{"database_id", "code", "recovery"},
						"properties": map[string]any{"database_id": identifier, "code": text, "recovery": recoverySchema()},
					}},
				},
			}
			properties := item["properties"].(map[string]any)
			properties["issue_code"] = map[string]any{"type": "string", "enum": []string{api.BackupScheduleIssueFirstRunOverdue}}
			properties["deadline_at"] = map[string]any{"type": "string", "format": "date-time"}
			properties["observed_at"] = map[string]any{"type": "string", "format": "date-time"}
			properties["limiting_environment_id"] = identifier
			properties["scheduled_at"] = map[string]any{"type": "string", "format": "date-time"}
			properties["verification_run_id"] = identifier
			properties["minimum_headroom_seconds"] = map[string]any{"type": "integer", "minimum": 0}
			properties["pending_diagnostics"] = postgresBackupPendingDiagnosticsSchema()
			properties["follow_up"] = postgresBackupFirstRunFollowUpSchema()
			properties["recovery"] = backupScheduleRecoveryReceiptSchema()
			properties["recovery_status"] = properties["first_run"]
			properties["recovery_next_step"] = backupScheduleRecoveryNextStepSchema()
		}
		props["items"] = map[string]any{"type": "array", "items": item}
	case name == projectBackupScheduleRecoveryTool || name == projectBackupScheduleRecoveryStatusTool:
		required = []string{"plan_id", "project", "project_id", "database", "database_id", "scope", "environments", "first_run_status", "observed_at", "status", "reason_code", "first_run"}
		identifier := map[string]any{"type": "string", "format": "uuid"}
		text := map[string]any{"type": "string"}
		commandArgs := map[string]any{"type": "array", "items": text}
		digest := map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"}
		add("string", "project", "database", "scope", "first_run_status", "first_run_error_code")
		for _, key := range []string{"plan_id", "project_id", "database_id", "schedule_revision"} {
			props[key] = identifier
		}
		props["observed_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["status"] = map[string]any{"type": "string", "enum": []string{
			api.BackupScheduleRecoveryReady, api.BackupScheduleRecoveryBlocked, api.BackupScheduleRecoverySuperseded,
		}}
		props["reason_code"] = map[string]any{"type": "string", "enum": []string{
			api.BackupScheduleRecoveryRefreshReady, api.BackupScheduleRecoveryFirstRunNotRetryable,
			api.BackupScheduleRecoveryScheduleUnavailable, api.BackupScheduleRecoveryScheduleBusy,
			api.BackupScheduleRecoverySourceUnavailable, api.BackupScheduleRecoveryDestinationUnavailable,
			api.BackupScheduleRecoveryRevisionChanged, api.BackupScheduleRecoveryAlreadyStarted,
		}}
		props["reviewed_environment_ids"] = map[string]any{"type": "array", "items": identifier}
		props["environments"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"environment", "environment_id", "workloads"},
			"properties": map[string]any{"environment": text, "environment_id": identifier,
				"workloads": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}},
		}}
		props["first_run"] = map[string]any{
			"type": "object", "required": []string{"api_path", "command_args"},
			"properties": map[string]any{"api_path": text, "command_args": commandArgs},
		}
		props["refresh_plan"] = map[string]any{
			"type": "object", "required": []string{"database_id", "bucket_app_id", "bucket_id", "daily_at_utc", "next_run_at", "plan_digest"},
			"properties": map[string]any{"database_id": identifier, "bucket_app_id": identifier, "bucket_id": identifier, "daily_at_utc": text,
				"next_run_at": map[string]any{"type": "string", "format": "date-time"}, "plan_digest": digest, "promotion_readiness_notice": text},
		}
		props["approval"] = map[string]any{
			"type": "object", "required": []string{"operation_id", "api_path", "request", "command_args"},
			"properties": map[string]any{
				"operation_id": identifier, "api_path": text, "command_args": commandArgs,
				"request": map[string]any{"type": "object", "required": []string{"plan_digest"}, "properties": map[string]any{"plan_digest": digest}},
			},
		}
		if name == projectBackupScheduleRecoveryStatusTool {
			required = []string{"plan_id", "project", "project_id", "database", "database_id", "scope", "environments", "first_run_status", "first_run", "recovery", "promotion_checks"}
			for _, key := range []string{"status", "reason_code", "observed_at", "refresh_plan", "approval"} {
				delete(props, key)
			}
			props["recovery"] = backupScheduleRecoveryReceiptSchema()
			props["promotion_handoff"] = environmentPromotionBackupHandoffSchema()
			props["promotion_checks"] = map[string]any{"type": "array", "items": map[string]any{
				"type": "object", "required": []string{"environment", "environment_id", "api_path", "command_args"},
				"properties": map[string]any{"environment": text, "environment_id": identifier, "api_path": text, "command_args": commandArgs},
			}}
			props["promotion_recheck"] = map[string]any{
				"type": "object", "required": []string{"status", "environments"},
				"properties": map[string]any{
					"status": map[string]any{"type": "string", "enum": []string{api.BackupSchedulePromotionReady,
						api.BackupSchedulePromotionBlocked, api.BackupSchedulePromotionIncomplete}},
					"environments": map[string]any{"type": "array", "items": map[string]any{
						"type": "object", "required": []string{"environment", "environment_id", "status", "reason_code"},
						"properties": map[string]any{
							"environment": text, "environment_id": identifier, "reason_code": text,
							"status": map[string]any{"type": "string", "enum": []string{api.BackupSchedulePromotionReady,
								api.BackupSchedulePromotionBlocked, api.BackupSchedulePromotionIncomplete, "not_applicable"}},
							"reviewed_database_bound": map[string]any{"type": "boolean"},
							"backup_check":            map[string]any{"type": "object", "required": []string{"status", "workloads", "databases"}},
						},
					}},
				},
			}
		}

	case name == projectBackupScheduleFirstRunTool:
		props["recovery"] = backupScheduleRecoveryReceiptSchema()
		props["recovery_next_step"] = backupScheduleRecoveryNextStepSchema()
		required = []string{"plan_id", "project", "project_id", "database", "database_id", "status", "headroom_gate", "scope", "minimum_headroom_seconds", "environments"}
		props["headroom_gate"] = map[string]any{"type": "string", "enum": []api.BackupScheduleHeadroomGate{
			api.BackupScheduleHeadroomPassed, api.BackupScheduleHeadroomPending, api.BackupScheduleHeadroomFailed, api.BackupScheduleHeadroomUnavailable,
		}}
		props["notification"] = map[string]any{
			"type": "object", "required": []string{"status"},
			"properties": map[string]any{
				"status": map[string]any{"type": "string", "enum": []api.BackupScheduleFirstRunNotificationStatus{
					api.BackupScheduleNotificationWaiting, api.BackupScheduleNotificationQueued, api.BackupScheduleNotificationSent,
					api.BackupScheduleNotificationFailed, api.BackupScheduleNotificationSkipped,
				}},
				"sent_at": map[string]any{"type": "string", "format": "date-time"},
			},
		}
		props["webhook_delivery"] = backupScheduleWebhookDeliverySchema()
		props["overdue_webhook_delivery"] = props["webhook_delivery"]
		props["pending_diagnostics"] = postgresBackupPendingDiagnosticsSchema()
		environmentIDs := map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "uuid"}}
		props["reviewed_environment_ids"] = environmentIDs
		props["follow_up"] = postgresBackupFirstRunFollowUpSchema()
		add("string", "project", "database", "error_code")
		add("integer", "minimum_headroom_seconds")
		add("number", "minimum_actual_headroom_seconds")
		for _, field := range []string{"plan_id", "project_id", "database_id", "schedule_revision", "run_id", "verification_run_id", "limiting_environment_id"} {
			props[field] = map[string]any{"type": "string", "format": "uuid"}
		}
		for _, field := range []string{"scheduled_at", "started_at", "delivered_at", "completed_at"} {
			props[field] = map[string]any{"type": "string", "format": "date-time"}
		}
		props["scope"] = map[string]any{"type": "string", "enum": []string{api.BackupScheduleImpactProjectScope, api.BackupScheduleImpactSelectedScope}}
		props["status"] = map[string]any{"type": "string", "enum": []string{
			"not_applied", "tracking_unavailable", "scheduled", "delivering", "awaiting_verification", "verifying",
			"met_headroom", "missed_headroom", "delivery_failed", "verification_failed", "verification_unavailable", "superseded",
		}}
		props["environments"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"environment", "environment_id", "workloads", "policy_revision"},
			"properties": map[string]any{
				"environment":                map[string]any{"type": "string"},
				"environment_id":             map[string]any{"type": "string", "format": "uuid"},
				"workloads":                  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"policy_revision":            map[string]any{"type": "integer"},
				"fresh_until":                map[string]any{"type": "string", "format": "date-time"},
				"projected_headroom_seconds": map[string]any{"type": "number"},
				"actual_headroom_seconds":    map[string]any{"type": "number"},
			},
		}}
	case name == projectBackupScheduleChangePlanTool:
		required = []string{"id", "expires_at", "current_daily_at_utc", "bucket_app_id", "bucket_id", "minimum_headroom_seconds", "impact"}
		add("string", "current_daily_at_utc")
		for _, field := range []string{"id", "bucket_app_id", "bucket_id"} {
			props[field] = map[string]any{"type": "string", "format": "uuid"}
		}
		props["expires_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["minimum_headroom_seconds"] = map[string]any{"type": "integer", "minimum": 0}
		props["impact"] = toolSuccessSchema(projectBackupScheduleImpactTool, detailed)
	case name == projectBackupScheduleRecommendationsTool:
		required = []string{"window_utc", "minimum_headroom_seconds", "status", "impact", "candidates"}
		add("string", "window_utc", "recommended_daily_at_utc")
		props["minimum_headroom_seconds"] = map[string]any{"type": "integer", "minimum": 0}
		props["status"] = map[string]any{"type": "string", "enum": []string{"recommended", "no_matching_time", "evidence_incomplete"}}
		props["impact"] = toolSuccessSchema(projectBackupScheduleImpactTool, detailed)
		props["candidates"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"daily_at_utc", "proposed_next_run_at", "status"},
			"properties": map[string]any{
				"daily_at_utc":            map[string]any{"type": "string"},
				"proposed_next_run_at":    map[string]any{"type": "string", "format": "date-time"},
				"status":                  map[string]any{"type": "string", "enum": []string{"fits", "below_minimum_headroom", "at_risk", "unknown"}},
				"limiting_environment_id": map[string]any{"type": "string", "format": "uuid"},
				"minimum_completion_seconds_before_expiry": map[string]any{"type": "number"},
			},
		}}
	case name == projectBackupScheduleImpactTool:
		required = []string{"project", "project_id", "database_id", "database_name", "daily_at_utc", "evaluated_at",
			"current_next_run_at", "proposed_next_run_at", "verify_after_delivery", "forecast_basis", "scope",
			"coverage_complete", "evaluated_environment_count", "status", "environments"}
		add("string", "project", "database_name", "daily_at_utc")
		add("integer", "evaluated_environment_count")
		add("boolean", "coverage_complete", "verify_after_delivery")
		add("number", "minimum_completion_seconds_before_expiry")
		for _, field := range []string{"project_id", "database_id", "limiting_environment_id"} {
			props[field] = map[string]any{"type": "string", "format": "uuid"}
		}
		for _, field := range []string{"evaluated_at", "current_next_run_at", "proposed_next_run_at"} {
			props[field] = map[string]any{"type": "string", "format": "date-time"}
		}
		props["forecast_basis"] = map[string]any{"type": "string", "enum": []string{api.BackupForecastCurrentScheduleHistory}}
		props["scope"] = map[string]any{"type": "string", "enum": []string{api.BackupScheduleImpactProjectScope, api.BackupScheduleImpactSelectedScope}}
		riskStatus := map[string]any{"type": "string", "enum": []string{"before_expiry", "at_risk", "unknown"}}
		props["status"] = riskStatus
		props["environments"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"environment", "environment_id", "workloads", "policy_revision", "backup_status", "status", "reason"},
			"properties": map[string]any{
				"environment":                      map[string]any{"type": "string"},
				"environment_id":                   map[string]any{"type": "string", "format": "uuid"},
				"workloads":                        map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"policy_revision":                  map[string]any{"type": "integer", "minimum": 0},
				"backup_status":                    map[string]any{"type": "string"},
				"status":                           riskStatus,
				"reason":                           map[string]any{"type": "string"},
				"fresh_until":                      map[string]any{"type": "string", "format": "date-time"},
				"start_seconds_before_expiry":      map[string]any{"type": "number"},
				"completion_seconds_before_expiry": map[string]any{"type": "number"},
				"completion_forecast":              postgresBackupCompletionForecastSchema(),
			},
		}}
	case name == environmentBackupSchedulePreviewTool:
		required = []string{"project", "project_id", "environment", "environment_id", "database_id", "database_name", "workloads",
			"policy_revision", "evaluated_at", "backup_status", "daily_at_utc", "current_next_run_at", "proposed_next_run_at", "verify_after_delivery", "forecast_basis"}
		add("string", "project", "environment", "database_name", "daily_at_utc")
		add("integer", "policy_revision")
		add("boolean", "verify_after_delivery")
		add("number", "start_seconds_before_expiry", "completion_seconds_before_expiry")
		for _, field := range []string{"project_id", "environment_id", "database_id"} {
			props[field] = map[string]any{"type": "string", "format": "uuid"}
		}
		for _, field := range []string{"evaluated_at", "current_next_run_at", "proposed_next_run_at", "fresh_until"} {
			props[field] = map[string]any{"type": "string", "format": "date-time"}
		}
		props["backup_status"] = map[string]any{"type": "string", "enum": []string{"passed", "stale", "missing", "unverified", "pending", "cleanup_pending", "failed", "unavailable"}}
		props["forecast_basis"] = map[string]any{"type": "string", "enum": []string{api.BackupForecastCurrentScheduleHistory}}
		props["workloads"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		props["completion_forecast"] = postgresBackupCompletionForecastSchema()
	case name == environmentBackupCheckTool:
		for field, code := range map[string]string{
			"batch_follow_up":           "plan_backup_refresh_batch",
			"proactive_batch_follow_up": "plan_at_risk_backup_refresh_batch",
		} {
			argFields := []string{"project", "environment"}
			argProps := map[string]any{"project": map[string]any{"type": "string"}, "environment": map[string]any{"type": "string"}}
			if field == "proactive_batch_follow_up" {
				argFields = append(argFields, "include_at_risk")
				argProps["include_at_risk"] = map[string]any{"type": "boolean", "const": true}
			}
			props[field] = map[string]any{
				"type": "object", "required": []string{"code", "eligible_database_count", "command_args", "mcp_tool", "mcp_args"},
				"properties": map[string]any{
					"code":                    map[string]any{"type": "string", "enum": []string{code}},
					"eligible_database_count": map[string]any{"type": "integer", "minimum": 2},
					"command_args":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"mcp_tool":                map[string]any{"type": "string", "enum": []string{planEnvironmentBackupBatchTool}},
					"mcp_args":                map[string]any{"type": "object", "required": argFields, "properties": argProps},
				},
			}
		}
		required = []string{"project_slug", "project_id", "environment", "environment_id", "evaluated_at", "status", "code", "inventory_complete", "max_age_seconds", "max_age_source", "workloads", "databases"}
		add("string", "project_slug", "project_id", "environment", "environment_id", "code")
		add("number", "max_age_seconds")
		add("boolean", "inventory_complete")
		add("object", "policy")
		add("string", "first_expiring_database_id")
		props["fresh_until"] = map[string]any{"type": "string", "format": "date-time"}
		props["seconds_remaining"] = map[string]any{"type": "number", "minimum": 0}
		props["next_steps"] = map[string]any{"type": "array", "items": postgresBackupNextStepSchema()}
		props["active_alert"] = map[string]any{
			"type": "object", "required": []string{"status", "code", "policy_revision", "warn_before_seconds", "databases"},
			"properties": map[string]any{
				"status":              map[string]any{"type": "string", "enum": []string{"warning", "expired"}},
				"code":                map[string]any{"type": "string"},
				"policy_revision":     map[string]any{"type": "integer"},
				"warn_before_seconds": map[string]any{"type": "integer"},
				"databases":           map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"follow_up":           postgresBackupFollowUpSchema("check_environment_backups"),
			},
		}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "blocked", "not_applicable", "incomplete"}}
		props["max_age_source"] = map[string]any{"type": "string", "enum": []string{"policy", "explicit"}}
		props["workloads"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"workload_slug", "app_id"},
			"properties": map[string]any{"workload_slug": map[string]any{"type": "string"}, "app_id": map[string]any{"type": "string"}},
		}}
		props["databases"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"backup_check", "bindings"},
			"properties": map[string]any{
				"delivery_error_code":    map[string]any{"type": "string"},
				"refresh_plan_available": map[string]any{"type": "boolean"},
				"refresh": map[string]any{"type": "object", "required": []string{"operation_id", "state"},
					"properties": map[string]any{
						"operation_id": map[string]any{"type": "string"},
						"state":        map[string]any{"type": "string", "enum": []string{"exporting", "delivering", "awaiting_verification", "verifying", "cleaning_up", "passed", "failed"}},
						"archive_id":   map[string]any{"type": "string"},
						"error_code":   map[string]any{"type": "string"},
					},
				},
				"schedule_timing": map[string]any{"type": "object", "required": []string{"code"},
					"properties": map[string]any{
						"code": map[string]any{"type": "string", "enum": []string{
							api.BackupScheduleRefreshInProgress, api.BackupScheduleMissing, api.BackupScheduleStartsAfterExpiry,
							api.BackupScheduleStartsAtExpiry, api.BackupScheduleManualVerification, api.BackupScheduleStartsBeforeExpiry,
						}},
						"fresh_until":           map[string]any{"type": "string", "format": "date-time"},
						"next_run_at":           map[string]any{"type": "string", "format": "date-time"},
						"seconds_before_expiry": map[string]any{"type": "number"},
						"verify_after_delivery": map[string]any{"type": "boolean"},
						"active_refresh_id":     map[string]any{"type": "string", "format": "uuid"},
						"follow_up":             postgresBackupFollowUpSchema("plan_backup_refresh", "follow_backup_refresh"),
						"completion_forecast":   postgresBackupCompletionForecastSchema(),
					},
				},
				"backup_check": postgresBackupCheckSchema(),
				"bindings":     map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
		}}
	case name == planEnvironmentBackupBatchTool:
		required = []string{"batch_id", "plan_digest", "project_slug", "project_id", "environment", "environment_id", "policy", "workloads", "databases"}
		add("string", "batch_id", "plan_digest", "project_slug", "project_id", "environment", "environment_id")
		add("object", "policy")
		add("boolean", "include_at_risk")
		add("array", "workloads")
		props["databases"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "properties": map[string]any{
				"database_id": map[string]any{"type": "string", "format": "uuid"},
				"action":      map[string]any{"type": "string", "enum": []string{"refresh", "ready", "in_progress", "needs_attention"}},
				"code":        map[string]any{"type": "string"},
				"fresh_until": map[string]any{"type": "string", "format": "date-time"},
				"plan":        map[string]any{"type": "object"},
			},
		}}
	case name == applyEnvironmentBackupBatchTool || name == getEnvironmentBackupBatchTool:
		props["progress"] = map[string]any{
			"type": "object", "required": []string{"evaluated_at", "total_databases", "verified_databases", "estimate_status"},
			"properties": map[string]any{
				"evaluated_at":             map[string]any{"type": "string", "format": "date-time"},
				"total_databases":          map[string]any{"type": "integer", "minimum": 1},
				"verified_databases":       map[string]any{"type": "integer", "minimum": 0},
				"active_database_id":       map[string]any{"type": "string", "format": "uuid"},
				"active_phase":             map[string]any{"type": "string", "enum": []string{"exporting", "delivering", "awaiting_verification", "verifying", "cleaning_up"}},
				"earliest_reviewed_expiry": map[string]any{"type": "string", "format": "date-time"},
				"estimate_status":          map[string]any{"type": "string", "enum": []string{"estimated", "unknown", "complete"}},
				"estimate_reason":          map[string]any{"type": "string"},
				"remaining_min_seconds":    map[string]any{"type": "integer", "minimum": 0},
				"remaining_max_seconds":    map[string]any{"type": "integer", "minimum": 0},
			},
		}
		if name == getEnvironmentBackupBatchTool {
			props["promotion_handoff"] = environmentPromotionBackupHandoffSchema()
		}
		required = []string{"plan", "state", "created_at", "items"}
		add("string", "created_at", "finished_at", "code")
		add("object", "plan", "backup_check")
		add("array", "items")
		props["state"] = map[string]any{"type": "string", "enum": []string{"running", "awaiting_resume", "waiting", "finished", "blocked"}}
	case name == planPostgresBackupRefreshTool:
		required = []string{"operation_id", "database_id", "bucket_app_id", "bucket_id", "daily_at_utc", "next_run_at", "plan_digest"}
		add("string", required...)
		add("string", "promotion_readiness_notice")
	case name == applyPostgresBackupRefreshTool || name == getPostgresBackupRefreshTool:
		required = []string{"operation_id", "database_id", "state", "created_at"}
		add("string", "operation_id", "database_id", "created_at", "archive_id", "error_code", "delivered_at", "finished_at")
		add("object", "verification")
		props["state"] = map[string]any{"type": "string", "enum": []string{"exporting", "delivering", "awaiting_verification", "verifying", "cleaning_up", "passed", "failed"}}
	case name == postgresBackupCheckTool:
		check := postgresBackupCheckSchema()
		required = check["required"].([]string)
		props = check["properties"].(map[string]any)
	case name == postgresBackupVerificationTool:
		required = []string{"database_id", "delivery_verifiable", "verified_latest"}
		add("string", "database_id", "latest_archive_id", "verification_blocker")
		add("boolean", "delivery_verifiable", "verified_latest", "verify_after_delivery", "verification_pending")
		add("object", "latest_run", "last_passed")
		props["last_delivered_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == postgresRestoreDrillSchedulePlanTool:
		required = []string{"source_database_id", "status", "code", "detail", "next_action", "every_seconds",
			"max_age_seconds", "check_names", "evaluated_at", "can_run_immediately"}
		add("string", "source_database_id", "code", "detail", "next_action", "expect_table")
		add("integer", "every_seconds")
		add("number", "max_age_seconds")
		add("boolean", "can_run_immediately")
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "attention", "blocked", "unknown"}}
		props["existing_schedule_revision"] = map[string]any{"type": "string", "format": "uuid"}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["projected_first_due_at"] = map[string]any{"type": "string", "format": "date-time"}
		names := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["check_names"] = names
		props["branch_capacity"] = map[string]any{"type": "object", "properties": map[string]any{
			"limit": map[string]any{"type": "integer"}, "used": map[string]any{"type": "integer"}, "available": map[string]any{"type": "integer"},
		}}
		props["restore_readiness"] = map[string]any{"type": "object"}
		props["warnings"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"code", "detail"},
			"properties": map[string]any{"code": map[string]any{"type": "string"}, "detail": map[string]any{"type": "string"}},
		}}
		props["steps"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "required": []string{"code", "detail"},
			"properties": map[string]any{
				"code": map[string]any{"type": "string"}, "detail": map[string]any{"type": "string"},
				"command_args": names, "command_args_template": names,
			},
		}}
	case name == postgresRestoreDrillScheduleTool:
		required = []string{"source_database_id", "enabled", "status", "code", "next_action", "billing"}
		add("string", "source_database_id", "code", "next_action", "billing", "expect_table", "last_run_id")
		add("boolean", "enabled")
		add("integer", "every_seconds")
		props["last_success"] = postgresRestoreDrillEvidenceSchema()
		props["last_scheduled_attempt"] = postgresRestoreDrillEvidenceSchema()
		props["schedule_revision"] = map[string]any{"type": "string", "format": "uuid"}
		props["check_names"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["status"] = map[string]any{"type": "string", "enum": []string{"disabled", "scheduled", "blocked"}}
		props["next_due_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["retry_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["update_preview"] = map[string]any{
			"type":     "object",
			"required": []string{"every_seconds", "next_due_at", "check_names", "changes_revision", "strict_evidence", "apply_command_args"},
			"properties": map[string]any{
				"every_seconds":      map[string]any{"type": "integer"},
				"next_due_at":        map[string]any{"type": "string", "format": "date-time"},
				"check_names":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"changes_revision":   map[string]any{"type": "boolean"},
				"strict_evidence":    map[string]any{"type": "string", "enum": []string{"unchanged", "fresh_run_required", "checks_required"}},
				"apply_command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		}
	case name == listPostgresRecoveryTool:
		required = []string{"project", "project_id", "environment", "environment_id", "evaluated_at", "max_age_seconds", "status", "code", "inventory_complete", "needs_attention_count", "unknown_count", "items"}
		add("string", "project", "project_id", "environment", "environment_id", "app", "code")
		add("number", "max_age_seconds")
		add("integer", "needs_attention_count", "unknown_count")
		add("boolean", "inventory_complete")
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "attention", "unknown", "not_applicable"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["items"] = postgresRecoveryRowSchema(detailed)
	case name == postgresRecoveryStatusTool:
		required = []string{"evaluated_at", "max_age_seconds", "database"}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		add("number", "max_age_seconds")
		props["database"] = map[string]any{"type": "object", "properties": map[string]any{
			"portable_backup": postgresRecoveryBackupSchema(), "alerts": postgresRecoveryAlertsSchema(),
			"scheduled_evidence":    toolSuccessSchema(postgresRestoreDrillCheckTool, detailed),
			"scheduled_grace_until": map[string]any{"type": "string", "format": "date-time"},
			"alert_policy": map[string]any{"type": "object", "properties": map[string]any{
				"require_scheduled_checks": map[string]any{"type": "boolean"},
			}},
		}}
		props["action"] = postgresRecoveryActionSchema()
		props["app_rehearsal"] = toolSuccessSchema(postgresAppRehearsalCheckTool, detailed)
		props["rehearsal_action"] = postgresRecoveryActionSchema()
		props["rehearsal_plan_action"] = postgresRecoveryActionSchema()
		props["rehearsal_plan_follow_up"] = map[string]any{"type": "object", "required": []string{"tool", "arguments"}, "properties": map[string]any{
			"tool": map[string]any{"type": "string", "enum": []string{postgresAppRehearsalPlanTool}},
			"arguments": map[string]any{"type": "object", "required": []string{"app", "database", "point_in_time", "probe_from_run_id"}, "properties": map[string]any{
				"app": map[string]any{"type": "string"}, "database": map[string]any{"type": "string"},
				"project": map[string]any{"type": "string"}, "environment": map[string]any{"type": "string"},
				"point_in_time":     map[string]any{"type": "string", "enum": []string{"latest"}},
				"probe_from_run_id": map[string]any{"type": "string"},
			}},
		}}
		props["rehearsal_follow_up"] = map[string]any{"type": "object", "required": []string{"tool", "arguments"}, "properties": map[string]any{
			"tool": map[string]any{"type": "string", "enum": []string{postgresAppRehearsalCheckTool, postgresAppRehearsalStatusTool}},
			"arguments": map[string]any{"type": "object", "required": []string{"app", "database"}, "properties": map[string]any{
				"app": map[string]any{"type": "string"}, "database": map[string]any{"type": "string"},
				"project": map[string]any{"type": "string"}, "environment": map[string]any{"type": "string"},
				"max_age": map[string]any{"type": "string"}, "run_id": map[string]any{"type": "string"},
			}},
		}}
	case name == postgresRestoreSwitchStatusTool:
		required = []string{"app", "switch", "next_action"}
		add("string", "app", "next_action")
		props["switch"] = map[string]any{"type": "object", "required": []string{"id", "app_id", "scope", "phase"}, "properties": map[string]any{
			"id": map[string]any{"type": "string"}, "app_id": map[string]any{"type": "string"},
			"scope": map[string]any{"type": "string"}, "phase": map[string]any{"type": "string"},
		}}
		receipt := map[string]any{"type": "object", "required": []string{"attempt_id", "attempted_at", "verification"}, "properties": map[string]any{
			"attempt_id": map[string]any{"type": "string"}, "attempted_at": map[string]any{"type": "string", "format": "date-time"},
			"verification": map[string]any{"type": "object", "required": []string{"status", "code", "detail"}, "properties": map[string]any{
				"status": map[string]any{"type": "string"}, "code": map[string]any{"type": "string"},
				"detail": map[string]any{"type": "string"}, "next_action": map[string]any{"type": "string"},
			}},
		}}
		props["latest_attempt"], props["last_pass"] = receipt, receipt
		props["check"] = map[string]any{"type": "object", "required": []string{"passed", "status", "code", "detail", "next_action", "evaluated_at", "max_age_seconds"}, "properties": map[string]any{
			"passed": map[string]any{"type": "boolean"}, "status": map[string]any{"type": "string"},
			"code": map[string]any{"type": "string"}, "detail": map[string]any{"type": "string"}, "next_action": map[string]any{"type": "string"},
			"evaluated_at": map[string]any{"type": "string", "format": "date-time"}, "max_age_seconds": map[string]any{"type": "number"},
			"evidence_attempt_id": map[string]any{"type": "string"}, "evidence_age_seconds": map[string]any{"type": "number"},
			"require_current": map[string]any{"type": "boolean"},
			"current_target":  map[string]any{"type": "string", "enum": []string{"matched", "changed", "unavailable", "not_checked"}},
		}}
	case name == postgresRestoreSwitchPreviewTool:
		required = []string{"app", "app_id", "scope", "source_database", "target_name", "point_in_time", "status", "code", "detail", "bindings", "other_app_count", "other_scope_binding_count", "downtime", "post_restore_writes"}
		add("string", "app", "app_id", "scope", "serving_deployment_id", "target_name", "code", "detail", "downtime", "post_restore_writes", "plan_hash", "next_action")
		add("object", "source_database", "restore_readiness", "database_capacity", "rehearsal")
		add("integer", "other_app_count", "other_scope_binding_count")
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "blocked", "unknown"}}
		props["point_in_time"] = map[string]any{"type": "string", "format": "date-time"}
		props["plan_expires_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["bindings"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case name == postgresAppRehearsalCheckTool:
		required = []string{"app", "app_id", "scope", "source_database_id", "passed", "status", "code", "detail", "next_action", "evaluated_at", "max_age_seconds"}
		add("string", "app", "app_id", "scope", "project_id", "environment_id", "source_database_id", "code", "detail", "next_action", "evidence_run_id")
		add("number", "max_age_seconds", "evidence_age_seconds")
		add("boolean", "passed")
		add("object", "latest_attempt", "last_success")
		props["status"] = map[string]any{"type": "string", "enum": []string{"passed", "missing", "pending", "failed", "stale", "unknown"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == postgresAppRehearsalStatusTool:
		required = []string{"id", "app", "source_database_id", "deployment_id", "point_in_time", "status", "phase", "cleanup", "created_at"}
		add("string", "scope", "project_id", "environment_id", "source_status", "source_code", "id", "app", "source_database_id", "deployment_id", "status", "phase", "failure_code", "failure_phase", "next_action", "cleanup")
		add("integer", "http_status", "elapsed_ms")
		add("boolean", "body_matched")
		for _, field := range []string{"point_in_time", "created_at", "finished_at"} {
			props[field] = map[string]any{"type": "string", "format": "date-time"}
		}
		props["restore_switch_follow_up"] = map[string]any{"type": "object", "required": []string{"tool", "arguments", "required_inputs"}, "properties": map[string]any{
			"tool":            map[string]any{"type": "string", "const": postgresRestoreSwitchPreviewTool},
			"required_inputs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"arguments": map[string]any{"type": "object", "required": []string{"app", "database", "rehearsal_run_id"}, "properties": map[string]any{
				"app": map[string]any{"type": "string"}, "database": map[string]any{"type": "string"},
				"project": map[string]any{"type": "string"}, "environment": map[string]any{"type": "string"},
				"rehearsal_run_id": map[string]any{"type": "string"},
			}},
		}}
	case name == postgresAppRehearsalPlanTool:
		required = []string{"app", "app_id", "scope", "source_database_id", "planned_access", "execution_status", "checked_at", "status", "code", "detail", "next_action"}
		add("string", "app", "app_id", "scope", "project_id", "environment_id", "organization", "source_database_id", "serving_deployment_id", "configuration_hash", "probe_path", "expected_body_sha256", "probe_source_run_id", "planned_access", "execution_status", "code", "detail", "next_action")
		add("object", "source_binding", "restore_readiness", "branch_capacity")
		props["verify_probe_action"] = map[string]any{"type": "object", "description": "Optional live GET. Invoking the tool requires deploy access and can wake the app.", "required": []string{"tool", "arguments"}, "properties": map[string]any{
			"tool": map[string]any{"type": "string", "const": applicationResponseTool},
			"arguments": map[string]any{"type": "object", "required": []string{"app", "deployment_id", "path", "expect_sha256"}, "properties": map[string]any{
				"app": map[string]any{"type": "string"}, "deployment_id": map[string]any{"type": "string"},
				"path": map[string]any{"type": "string"}, "expect_sha256": map[string]any{"type": "string"},
				"project": map[string]any{"type": "string"}, "environment": map[string]any{"type": "string"},
				"project_id": map[string]any{"type": "string"}, "environment_id": map[string]any{"type": "string"},
			}},
		}}
		props["probe_setup"] = map[string]any{"type": "object", "required": []string{"cli_flags", "mcp_fields"}, "properties": map[string]any{
			"cli_flags":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"mcp_fields": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		}}
		props["admission"] = map[string]any{"type": "object", "required": []string{"status", "code", "detail", "next_action", "checked_at"}, "properties": map[string]any{
			"status":      map[string]any{"type": "string", "enum": []string{"requires_approval", "blocked", "unknown"}},
			"code":        map[string]any{"type": "string"},
			"detail":      map[string]any{"type": "string"},
			"next_action": map[string]any{"type": "string"},
			"checked_at":  map[string]any{"type": "string", "format": "date-time"},
			"app_capacity": map[string]any{"type": "object", "required": []string{"limit", "used", "available"}, "properties": map[string]any{
				"limit":     map[string]any{"type": "integer"},
				"used":      map[string]any{"type": "integer"},
				"available": map[string]any{"type": "integer"},
			}},
		}}
		add("integer", "copy_ttl_seconds")
		props["point_in_time"] = map[string]any{"type": "string", "format": "date-time"}
		props["checked_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "blocked", "unknown"}}
	case name == postgresRestoreDrillPlanTool:
		required = []string{"source_database_id", "status", "code", "detail", "evaluated_at", "copy_ttl_seconds", "billing", "next_action"}
		add("string", "source_database_id", "code", "detail", "expect_table", "billing", "next_action")
		add("integer", "copy_ttl_seconds")
		add("object", "restore_readiness", "branch_capacity")
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "blocked", "unknown"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["point_in_time"] = map[string]any{"type": "string", "format": "date-time"}
		for _, field := range []string{"command_args", "verification_command_args"} {
			props[field] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		}
	case name == diagnosePostgresTool:
		required = []string{"healthy", "app", "app_id", "scope", "runtime_key", "database", "bindings", "serving_deployment_ids", "checks"}
		add("boolean", "healthy")
		add("string", "app", "app_id", "scope", "runtime_key", "deployment_id", "deployment_status", "release_status")
		add("object", "database")
		add("object", "latest_restore_drill", "latest_restore_drill_attempt")
		props["recovery"] = map[string]any{
			"type": "object", "required": []string{"status", "code"},
			"properties": map[string]any{
				"status": map[string]any{"type": "string"},
				"code":   map[string]any{"type": "string"},
				"action": postgresRecoveryActionSchema(),
			},
		}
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
		add("string", "app", "base_sha", "head_sha", "app_root", "status", "code")
		add("integer", "pr")
		props["run"] = toolSuccessSchema(getManagedPostgresMigrationRunTool, detailed)
		props["traffic"] = postgresMigrationTrafficToolSchema()
		props["traffic_setup"] = postgresMigrationTrafficSetupToolSchema()
		budgetSchema := map[string]any{
			"type": "object", "required": []string{"status", "code", "next_action"},
			"properties": map[string]any{
				"status": map[string]any{"enum": []string{"pending", "passed", "failed", "insufficient_evidence"}},
				"code":   map[string]any{"type": "string"}, "next_action": map[string]any{"type": "string"},
				"path": map[string]any{"type": "string"}, "operation": map[string]any{"enum": []string{"read", "write"}},
				"workload": map[string]any{"type": "string"},
				"limit_ms": map[string]any{"type": "integer", "minimum": 0}, "observed_ms": map[string]any{"type": "integer", "minimum": 0},
			},
		}
		props["traffic_budget"] = budgetSchema
		stringsSchema := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["writer_compatibility"] = map[string]any{
			"type": "object", "required": []string{"status", "code", "path", "fixture_path"},
			"properties": map[string]any{
				"status": map[string]any{"enum": []string{"not_configured", "pending", "blocked", "passed", "failed", "incomplete"}},
				"code":   map[string]any{"type": "string"}, "path": map[string]any{"type": "string"},
				"fixture_path": map[string]any{"type": "string"}, "run_id": map[string]any{"type": "string"},
				"postgres_major": map[string]any{"type": "integer"},
				"cases": map[string]any{"type": "array", "maxItems": api.MaxPostgresMigrationWriterCases, "items": map[string]any{
					"type": "object", "required": []string{"name", "status", "code"},
					"properties": map[string]any{
						"name": map[string]any{"type": "string"}, "status": map[string]any{"enum": []string{"passed", "failed", "unavailable", "not_run"}},
						"code": map[string]any{"type": "string"}, "check": map[string]any{"enum": []string{"write", "parity", "legacy_read"}},
						"sqlstate": map[string]any{"type": "string"}, "rows_affected": map[string]any{"type": "integer", "minimum": 0},
						"verify_args": stringsSchema,
					},
				}},
			},
		}
		props["fix_suggestions"] = map[string]any{
			"type": "array", "maxItems": api.MaxHostedPostgresMigrationLockRisks,
			"items": map[string]any{
				"type": "object", "required": []string{"code", "finding_code", "path", "prerequisites", "preview_args", "verify_args"},
				"properties": map[string]any{
					"code": map[string]any{"type": "string"}, "finding_code": map[string]any{"type": "string"},
					"path": map[string]any{"type": "string"}, "line": map[string]any{"type": "integer", "minimum": 1},
					"workload":      map[string]any{"type": "string"},
					"prerequisites": stringsSchema, "preview_args": stringsSchema, "verify_args": stringsSchema,
					"blockers": map[string]any{"type": "array", "items": map[string]any{
						"type": "object", "required": []string{"code", "next_action"},
						"properties": map[string]any{"code": map[string]any{"type": "string"}, "next_action": map[string]any{"type": "string"}},
					}},
					"stages": map[string]any{"type": "array", "items": map[string]any{
						"type": "object", "required": []string{"id", "action"},
						"properties": map[string]any{"id": map[string]any{"type": "string"}, "action": map[string]any{"type": "string"},
							"application_changes": stringsSchema, "checks": stringsSchema},
					}},
				},
			},
		}
		props["traffic_coverage"] = map[string]any{
			"type": "object", "required": []string{"mode", "probe_limit", "files"},
			"properties": map[string]any{
				"mode":          map[string]any{"enum": []string{api.PostgresMigrationTrafficAllFlagged}},
				"probe_limit":   map[string]any{"type": "integer", "minimum": 1},
				"analysis_code": map[string]any{"enum": []string{api.PostgresMigrationTrafficAnalysisTruncated, api.PostgresMigrationTrafficAnalysisUnavailable}},
				"files": map[string]any{"type": "array", "maxItems": api.MaxHostedPostgresMigrationLockRisks, "items": map[string]any{
					"type": "object", "required": []string{"path", "status", "code"},
					"properties": map[string]any{
						"path": map[string]any{"type": "string"}, "code": map[string]any{"type": "string"},
						"status":  map[string]any{"enum": []string{"passed", "failed", "unmeasured"}},
						"traffic": postgresMigrationTrafficToolSchema(), "budget": budgetSchema,
					},
				}},
			},
		}
		props["traffic_workloads"] = map[string]any{
			"type": "array", "maxItems": api.MaxPostgresMigrationTrafficWorkloads,
			"items": map[string]any{
				"type": "object", "required": []string{"name", "status"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string"}, "status": map[string]any{"enum": []string{"passed", "failed", "unmeasured"}},
					"path": map[string]any{"type": "string"}, "budget": budgetSchema, "replay_args": stringsSchema,
					"traffic": postgresMigrationTrafficToolSchema(), "traffic_coverage": props["traffic_coverage"],
				},
			},
		}
		props["lock_probe"] = map[string]any{
			"type": "object", "required": []string{"outcome"},
			"properties": map[string]any{
				"outcome": map[string]any{"enum": []string{api.PostgresMigrationContentionObserved,
					api.PostgresMigrationNoContentionObserved, api.PostgresMigrationLockProbeSkipped}},
				"code": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"},
				"line": map[string]any{"type": "integer", "minimum": 1}, "schema": map[string]any{"type": "string"},
				"table": map[string]any{"type": "string"}, "lock_budget_ms": map[string]any{"type": "integer", "minimum": 1},
				"next_action": map[string]any{"type": "string"},
			},
		}
		props["lock_risks_truncated"] = map[string]any{"type": "boolean"}
		props["lock_risks"] = map[string]any{
			"type": "array", "maxItems": api.MaxHostedPostgresMigrationLockRisks,
			"items": map[string]any{
				"type": "object", "required": []string{"code", "path", "next_action"},
				"properties": map[string]any{
					"code": map[string]any{"enum": []string{api.PostgresMigrationIndexBuildBlocksWrites,
						api.PostgresMigrationColumnTypeMayRewrite, api.PostgresMigrationLockAnalysisUnavailable}},
					"path": map[string]any{"type": "string"}, "line": map[string]any{"type": "integer", "minimum": 1},
					"schema": map[string]any{"type": "string"}, "table": map[string]any{"type": "string"},
					"next_action": map[string]any{"type": "string"},
				},
			},
		}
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
		add("integer", "tested_postgres_major")
		add("string", "run_id", "app_id", "source_database_id", "database_id", "status", "step", "base_sha", "head_sha", "created_at", "expires_at", "cleaned_at", "code", "sqlstate")
		add("object", "base_smoke", "head_smoke")
	case name == firstGitProductionTrackingTool:
		required = []string{"status", "app", "repository", "branch", "head_sha", "serving_commit_sha", "activation_deployment_id", "production_url"}
		add("string", "status", "app", "repository", "branch", "head_sha", "serving_commit_sha", "activation_deployment_id", "production_url",
			"review_token", "review_expires_at", "binding_id", "enabled_at")
		add("object", "release", "public_proof")
	case name == listFirstGitPreviewsTool:
		required = []string{"items"}
		props["items"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case name == planFirstGitPreviewTool || name == continueFirstGitPreviewTool:
		required = []string{"status", "commit_sha", "source_root", "framework", "start_command", "check_path", "app", "preview_app", "visibility", "verified"}
		add("string", "operation_id", "pull_request", "repository_url", "commit_sha", "current_head_sha", "head_status", "source_root", "base_branch", "framework", "start_command",
			"check_path", "app", "preview_app", "preview_url", "review_url", "review_expires_at", "deployment_id", "deployment_status")
		add("boolean", "verified", "automatic_previews", "repository_previews")
		add("integer", "preview_app_limit")
		add("object", "verification", "proof", "quota")
		props["activation"] = map[string]any{
			"type": "object", "required": []string{"production_url", "traffic_percent"},
			"properties": map[string]any{
				"production_url":    map[string]any{"type": "string"},
				"visibility":        map[string]any{"type": "string", "enum": []string{"internal", "public"}},
				"traffic_percent":   map[string]any{"type": "integer", "enum": []int{0, 100}},
				"review_token":      map[string]any{"type": "string"},
				"review_expires_at": map[string]any{"type": "string"},
				"accepted_at":       map[string]any{"type": "string"},
				"proof":             map[string]any{"type": "object"},
			},
		}
		props["production"] = map[string]any{
			"type": "object", "required": []string{"preview_deployment_id", "scope", "traffic_percent"},
			"properties": map[string]any{
				"preview_deployment_id": map[string]any{"type": "string"},
				"scope":                 map[string]any{"type": "string", "const": api.DefaultEnvScope},
				"traffic_percent":       map[string]any{"type": "integer", "const": 0},
			},
		}
		props["secret_entry"] = map[string]any{
			"type": "object", "required": []string{"key", "scope", "entry_url", "expires_at"},
			"properties": map[string]any{
				"key": map[string]any{"type": "string"}, "scope": map[string]any{"type": "string", "enum": []string{api.PreviewEnvScope, api.DefaultEnvScope}},
				"entry_url": map[string]any{"type": "string"}, "expires_at": map[string]any{"type": "string"},
			},
		}
		props["missing_keys"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["visibility"] = map[string]any{"type": "string", "enum": []string{"internal", "public"}}
		props["status"] = map[string]any{"type": "string", "enum": []string{"review_required", "configuration_required", "quota_blocked", "review_expired", "review_stale", "pending", "deployment_failed", "ready_for_verification", "response_failed", "verified", "withdrawn", "superseded"}}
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
			add("object", "apply_if_approved", "verify_after_apply")
			add("string", "comparison_id", "target_deployment_id", "expected_current_deployment_id", "rollback_verify_path")
			add("array", "rollback_checks")
		}
		if name == "gregale_plan_environment_promotion" {
			props["postgres_schema"] = map[string]any{
				"type": "object", "additionalProperties": false,
				"required": []string{"manifest_sha256", "status", "code", "next_step", "databases"},
				"properties": map[string]any{
					"manifest_sha256": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"},
					"status":          map[string]any{"const": "match"},
					"code":            map[string]any{"type": "string"},
					"next_step":       map[string]any{"type": "string"},
					"databases": map[string]any{
						"type": "array", "minItems": 1, "maxItems": api.MaxPromotionPostgresSchemaBaselines,
						"items": map[string]any{
							"type": "object", "additionalProperties": false, "required": []string{"database_id", "status", "code"},
							"properties": map[string]any{
								"database_id": map[string]any{"type": "string", "format": "uuid"},
								"status":      map[string]any{"const": "match"},
								"code":        map[string]any{"type": "string"},
							},
						},
					},
				},
			}
			props["postgres_writer"] = map[string]any{
				"type": "object", "additionalProperties": false,
				"required": []string{"manifest", "status", "code", "next_step", "source", "destination", "enforced_at_promotion"},
				"properties": map[string]any{
					"manifest":              writerEvidenceSelectionSchema(true),
					"status":                map[string]any{"type": "string", "const": "passed"},
					"code":                  map[string]any{"type": "string"},
					"next_step":             map[string]any{"type": "string"},
					"source":                writerEvidenceReleaseSchema(true),
					"destination":           writerEvidenceReleaseSchema(true),
					"enforced_at_promotion": map[string]any{"type": "boolean", "const": true},
				},
			}
			props["promotion_backup_policy"] = map[string]any{
				"type": "object", "required": []string{"revision", "max_age_seconds"},
				"properties": map[string]any{
					"revision":        map[string]any{"type": "integer"},
					"max_age_seconds": map[string]any{"type": "integer"},
				},
			}
			props["postgres_recovery"] = map[string]any{
				"type": "object", "required": []string{"environment", "evaluated_at", "max_age_seconds", "status", "code", "databases"},
				"properties": map[string]any{
					"environment":            map[string]any{"type": "string"},
					"evaluated_at":           map[string]any{"type": "string", "format": "date-time"},
					"max_age_seconds":        map[string]any{"type": "number"},
					"status":                 map[string]any{"type": "string", "enum": []string{"ready", "attention", "unknown", "not_applicable"}},
					"code":                   map[string]any{"type": "string"},
					"backup_max_age_seconds": map[string]any{"type": "number"},
					"databases": map[string]any{
						"type": "array", "items": map[string]any{
							"type": "object", "properties": map[string]any{"backup_check": postgresBackupCheckSchema()},
						},
					},
				},
			}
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
	case name == findToolsName:
		required = []string{"tools", "added", "remaining_unlisted", "note"}
		add("array", "tools", "removed")
		add("integer", "added", "remaining_unlisted")
		add("string", "note")
	case name == "gregale_context":
		required = []string{"profile", "api_base", "read_only", "account", "capabilities", "toolsets"}
		add("object", "account", "request_access", "capabilities", "access", "workflow_tools", "workflow_next")
		add("array", "toolsets")
		add("boolean", "read_only")
		add("string", "profile", "api_base", "server_version")
	case name == scanIncidentSignalsTool:
		add("object", "route_freshness")
		required = []string{"app", "app_id", "scope", "resource_uri", "status", "window_end", "partial", "checks", "findings"}
		add("string", "app", "app_id", "scope", "project_id", "environment_id", "status", "window_end", "resource_uri")
		add("boolean", "partial")
		add("array", "checks", "findings", "follow_up", "serving_deployment_ids")
	case name == "gregale_get_scoped_incident_bundle":
		add("object", "freshness")
		add("boolean", "compact")
		required = []string{"schema_version", "app", "app_id", "scope", "status", "generated_at"}
		add("string", "schema_version", "app", "app_id", "scope", "project_id", "environment_id", "status", "generated_at")
		add("object", "triage", "health", "evidence", "route_selection", "route", "request_window", "verification_baseline", "diagnosis", "rollback_review", "remediation", "recovery")
	case name == "gregale_verify_incident_recovery":
		required = []string{"schema_version", "app", "app_id", "scope", "verdict", "reason", "summary", "checked_at"}
		add("string", "schema_version", "app", "app_id", "scope", "project_id", "environment_id", "verdict", "reason", "summary", "checked_at", "retry_at", "rollback_plan_id")
		add("object", "traffic", "baseline", "current", "current_window", "route", "change", "rollback_operation", "latency", "recovery", "next", "effectiveness")
	case name == "gregale_get_health":
		add("string", "status", "evaluated_at", "latest_deployment_id")
		add("integer", "valid_for_seconds")
		add("object", "triage", "routes", "next")
		props["serving_deployment_ids"] = map[string]any{"type": []string{"array", "null"}, "items": map[string]any{"type": "string"}}
	case name == "gregale_wait_deployment":
		required = []string{"terminal", "pending"}
		add("boolean", "terminal", "pending")
		add("object", "deployment", "serving_verification")
		add("string", "status", "deployment_id", "promotion_attempt_id")
	case name == "gregale_get_logs":
		add("array", "items", "gaps")
		add("boolean", "truncated")
		add("string", "source")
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
		if name == "gregale_verify_plan" {
			add("object", "release_comparison")
			if detailed {
				props["release_comparison"] = releaseComparisonSchema()
			}
		}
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
		add("boolean", "compact")
		required = []string{"app_id", "scope", "operation", "checked_at", "checks", "authorization_preview"}
		add("string", "app_id", "scope", "project_id", "environment_id", "operation", "basis", "limitations")
		props["operation"] = map[string]any{"type": "string", "enum": []string{"deploy", "restart", "scale", "env_change"}}
		props["checked_at"] = map[string]any{"type": "string", "format": "date-time"}
		add("object", "checks", "configuration_preflight")
		finding := map[string]any{"type": "object", "required": []string{"code", "action"},
			"properties": map[string]any{"code": map[string]any{"type": "string"}, "action": map[string]any{"type": "string"}}}
		findings := map[string]any{"type": "array", "items": finding}
		props["deployment_readiness"] = map[string]any{
			"type": "object", "required": []string{"status", "execution_mode", "blockers", "unknowns", "warnings", "deferred_checks"},
			"properties": map[string]any{
				"status":         map[string]any{"type": "string", "enum": []string{"blocked", "inconclusive", "needs_attention", "no_observed_blockers"}},
				"execution_mode": map[string]any{"type": "string"},
				"blockers":       findings, "unknowns": findings, "warnings": findings,
				"deferred_checks": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"review":          map[string]any{"type": "object", "required": []string{"status", "tool", "pinned_arguments", "required_inputs"}},
			},
		}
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
	case name == reportDocsProblemTool:
		required = []string{"reported", "id", "page"}
		add("string", "id", "page", "section")
		add("boolean", "reported")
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
	case name == getGitHubPushReleaseTool || name == verifyGitHubPushReleaseTool:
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
		add("boolean", "production_check_available")
		add("string", "verify_production_tool")
		add("object", "production_proof", "current_production")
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
	case name == migrationCheckTool:
		required = []string{"deployment_id", "status", "migrations", "new_migrations", "risks", "unread"}
		add("string", "deployment_id", "status", "policy", "baseline_deployment_id", "note")
		add("integer", "migrations")
		add("boolean", "accepted", "truncated")
		props["risks"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"code", "effect", "path", "next_action"}}}
	case name == visualCheckTool:
		required = []string{"deployment_id", "app", "state", "pages", "holding", "person_must_accept"}
		add("string", "deployment_id", "app", "state", "detail", "base_deployment_id")
		add("boolean", "holding", "person_must_accept")
		props["pages"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"page", "path", "state", "pictures"}}}
	case name == releaseNotesTool:
		required = []string{"app", "deployment_id", "commits_known", "total_commits", "commits", "pull_requests", "authors", "details_truncated"}
		add("string", "app", "deployment_id", "against", "commits_note", "change_summary")
		add("integer", "total_commits")
		add("boolean", "commits_known", "details_truncated")
		add("object", "summary", "compare")
		props["commits"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"sha", "subject", "url"}}}
		props["pull_requests"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"number", "title", "url"}}}
	case name == releaseReportTool:
		required = []string{"days", "from", "until", "current", "previous", "apps"}
		add("string", "app")
		add("integer", "days")
		add("object", "current", "previous")
		add("boolean", "truncated")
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

func postgresMigrationTrafficSetupToolSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"status", "code", "next_action"},
		"properties": map[string]any{
			"status": map[string]any{"enum": []string{api.PostgresMigrationTrafficSetupEnabled, api.PostgresMigrationTrafficSetupPendingBaseMerge,
				api.PostgresMigrationTrafficSetupDisabled, api.PostgresMigrationTrafficSetupInvalid,
				api.PostgresMigrationTrafficSetupChecking, api.PostgresMigrationTrafficSetupUnavailable}},
			"code": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"},
			"revision":    map[string]any{"enum": []string{"base", "head"}},
			"next_action": map[string]any{"type": "string"},
			"coverage":    map[string]any{"enum": []string{api.PostgresMigrationTrafficAllFlagged}},
			"workloads":   map[string]any{"type": "array", "maxItems": api.MaxPostgresMigrationTrafficWorkloads, "items": map[string]any{"type": "string"}},
			"measurement": map[string]any{
				"type": "object", "required": []string{"status", "code", "next_action"},
				"properties": map[string]any{
					"status": map[string]any{"enum": []string{api.PostgresMigrationTrafficWaitingForRehearsal, api.PostgresMigrationTrafficMeasured,
						api.PostgresMigrationTrafficNotMeasured, api.PostgresMigrationTrafficSetupUnavailable}},
					"code": map[string]any{"type": "string"}, "next_action": map[string]any{"type": "string"},
				},
			},
		},
	}
}

func postgresMigrationTrafficToolSchema() map[string]any {
	sample := map[string]any{
		"type": "object", "required": []string{"status", "duration_ms", "lock_wait_observed", "blocked_by_migration"},
		"properties": map[string]any{
			"status":      map[string]any{"enum": []string{"completed", "failed", "lock_timeout", "lock_unavailable", "statement_timeout", "query_canceled"}},
			"duration_ms": map[string]any{"type": "integer", "minimum": 0},
			"sqlstate":    map[string]any{"type": "string"}, "lock_wait_observed": map[string]any{"type": "boolean"},
			"blocked_by_migration": map[string]any{"type": "boolean"},
		},
	}
	phase := map[string]any{"type": "object", "properties": map[string]any{"read": sample, "write": sample}}
	return map[string]any{
		"type": "object", "required": []string{"outcome", "lock_budget_ms"},
		"properties": map[string]any{
			"outcome": map[string]any{"enum": []string{api.PostgresMigrationTrafficMeasured, api.PostgresMigrationTrafficNotMeasured}},
			"code":    map[string]any{"type": "string"}, "path": map[string]any{"type": "string"},
			"lock_budget_ms": map[string]any{"type": "integer", "minimum": 1}, "baseline": phase, "during": phase,
		},
	}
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

func environmentPromotionGateStatusSchema(schemaGate bool) map[string]any {
	readSchema := func(tool string, fields ...string) map[string]any {
		properties := make(map[string]any, len(fields))
		for _, field := range fields {
			properties[field] = map[string]any{"type": "string"}
		}
		if tool == postgresWriterEvidenceTool {
			properties["pr"] = map[string]any{"type": "integer", "minimum": 1}
		}
		return map[string]any{
			"type": "object", "required": []string{"tool", "arguments"},
			"properties": map[string]any{
				"tool": map[string]any{"const": tool},
				"arguments": map[string]any{
					"type": "object", "required": fields, "properties": properties, "additionalProperties": false,
				},
			},
		}
	}
	required := []string{"phase", "status", "code", "checked_at", "next_action", "next_step"}
	properties := map[string]any{
		"phase":         map[string]any{"enum": []string{"admission", "dispatch"}},
		"status":        map[string]any{"type": "string"},
		"code":          map[string]any{"type": "string"},
		"checked_at":    map[string]any{"type": "string", "format": "date-time"},
		"wait_deadline": map[string]any{"type": "string", "format": "date-time"},
		"next_action":   map[string]any{"enum": []string{"poll_promotion", "review_new_plan", "none"}},
		"next_step":     map[string]any{"type": "string"},
	}
	poll := readSchema(environmentPromotionStatusTool, "project", "environment", "promotion_id")
	if schemaGate {
		required = append(required, "manifest_sha256")
		properties["manifest_sha256"] = map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"}
		properties["follow_up"] = poll
	} else {
		properties["follow_up"] = map[string]any{"oneOf": []any{
			poll, readSchema(postgresWriterEvidenceTool, "project", "from_environment", "to_environment", "app", "pr", "migration"),
		}}
	}
	return map[string]any{"type": "object", "required": required, "properties": properties}
}

func writerEvidenceReleaseSchema(requireCommit bool) map[string]any {
	required := []string{"deployment_id"}
	if requireCommit {
		required = append(required, "commit_sha")
	}
	return map[string]any{
		"type": "object", "required": required, "additionalProperties": false,
		"properties": map[string]any{
			"deployment_id":  map[string]any{"type": "string"},
			"release_set_id": map[string]any{"type": "string"},
			"commit_sha":     map[string]any{"type": "string", "pattern": "^[0-9a-f]{40}$"},
		},
	}
}

func writerEvidenceSelectionSchema(manifest bool) map[string]any {
	required := []string{"app", "pr", "migration"}
	fields := map[string]any{
		"app":       map[string]any{"type": "string"},
		"pr":        map[string]any{"type": "integer", "minimum": 1},
		"migration": map[string]any{"type": "string"},
	}
	if manifest {
		required = append(required, "schema_version", "base_sha", "head_sha")
		fields["schema_version"] = map[string]any{"type": "integer", "const": 1}
		fields["base_sha"] = map[string]any{"type": "string", "pattern": "^[0-9a-f]{40}$"}
		fields["head_sha"] = map[string]any{"type": "string", "pattern": "^[0-9a-f]{40}$"}
	}
	return map[string]any{"type": "object", "required": required, "properties": fields, "additionalProperties": false}
}

func postgresRecoveryActionSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"code", "database_id", "command_args"},
		"properties": map[string]any{
			"code":         map[string]any{"type": "string"},
			"database_id":  map[string]any{"type": "string"},
			"run_id":       map[string]any{"type": "string"},
			"command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	}
}

func postgresBackupNextStepSchema() map[string]any {
	props := map[string]any{
		"kind":       map[string]any{"type": "string", "enum": []string{"wait_for_automatic_verification", "wait_for_verification", "wait_for_cleanup", "verify_current_archive", "refresh_delivery", "inspect_verification_failure", "inspect_delivery", "inspect_backup_evidence"}},
		"retry_when": map[string]any{"type": "string", "enum": []string{"saved_policy_ready", "explicit_check_ready"}},
		"bindings":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		"action":     postgresRecoveryActionSchema(),
		"follow_up":  postgresBackupFollowUpSchema("plan_backup_refresh", "follow_backup_refresh", "inspect_backup_destination"),
	}
	for _, field := range []string{"reason_code", "instruction", "database_id", "archive_id", "run_id", "failure_code"} {
		props[field] = map[string]any{"type": "string"}
	}
	return map[string]any{"type": "object", "required": []string{"kind", "reason_code", "instruction", "retry_when", "database_id", "bindings", "action"}, "properties": props}
}

func postgresBackupCompletionForecastSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"status", "reason", "sample_count"},
		"properties": map[string]any{
			"status": map[string]any{"type": "string", "enum": []string{"estimated", "unknown"}},
			"reason": map[string]any{"type": "string", "enum": []string{
				api.BackupCompletionBeforeExpiry, api.BackupCompletionMayMiss, api.BackupCompletionAfterExpiry,
				api.BackupCompletionInsufficient, api.BackupCompletionUnavailable, api.BackupCompletionManual, api.BackupCompletionStartUnknown,
			}},
			"sample_count":           map[string]any{"type": "integer", "minimum": 0, "maximum": 7},
			"earliest_completion_at": map[string]any{"type": "string", "format": "date-time"},
			"latest_completion_at":   map[string]any{"type": "string", "format": "date-time"},
			"follow_up":              postgresBackupFollowUpSchema("plan_backup_refresh"),
		},
	}
}

func postgresBackupFollowUpSchema(codes ...string) map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"code", "command_args"},
		"properties": map[string]any{
			"code":         map[string]any{"type": "string", "enum": codes},
			"command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"mcp_tool":     map[string]any{"type": "string"},
			"mcp_args":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		},
	}
}

func postgresBackupCheckSchema() map[string]any {
	props := map[string]any{
		"passed":      map[string]any{"type": "boolean"},
		"status":      map[string]any{"type": "string", "enum": []string{"passed", "missing", "unverified", "pending", "cleanup_pending", "failed", "unavailable", "stale"}},
		"latest_run":  postgresBackupReceiptSchema(),
		"last_passed": postgresBackupReceiptSchema(),
		"action":      postgresRecoveryActionSchema(),
	}
	for _, field := range []string{"database_id", "code", "detail", "latest_archive_id"} {
		props[field] = map[string]any{"type": "string"}
	}
	for _, field := range []string{"max_age_seconds", "archive_age_seconds"} {
		props[field] = map[string]any{"type": "number"}
	}
	for _, field := range []string{"evaluated_at", "last_delivered_at", "captured_at", "checked_at"} {
		props[field] = map[string]any{"type": "string", "format": "date-time"}
	}
	return map[string]any{
		"type": "object", "required": []string{"database_id", "passed", "status", "code", "detail", "evaluated_at", "max_age_seconds"},
		"properties": props,
	}
}

func postgresBackupReceiptSchema() map[string]any {
	receiptFields := map[string]any{}
	for _, name := range []string{"run_id", "database_id", "archive_id", "state", "error_code", "cleanup_code"} {
		receiptFields[name] = map[string]any{"type": "string"}
	}
	for _, name := range []string{"delivered_at", "captured_at", "checked_at", "created_at", "finished_at"} {
		receiptFields[name] = map[string]any{"type": "string", "format": "date-time"}
	}
	return map[string]any{
		"type": "object", "required": []string{"run_id", "database_id", "archive_id", "state", "delivered_at", "created_at"},
		"properties": receiptFields,
	}
}

func postgresRecoveryBackupSchema() map[string]any {
	receipt := postgresBackupReceiptSchema()
	return map[string]any{
		"type": "object", "required": []string{"state", "verified_latest"},
		"properties": map[string]any{
			"state": map[string]any{"type": "string", "enum": []string{"no_delivery", "delivered_unverified", "delivery_unverifiable",
				"verification_running", "verification_failed", "cleanup_pending", "verified"}},
			"verified_latest":       map[string]any{"type": "boolean"},
			"last_delivered_at":     map[string]any{"type": "string", "format": "date-time"},
			"latest_archive_id":     map[string]any{"type": "string"},
			"verify_after_delivery": map[string]any{"type": "boolean"},
			"verification_pending":  map[string]any{"type": "boolean"},
			"verification_blocker":  map[string]any{"type": "string"},
			"latest_run":            receipt,
			"last_passed":           receipt,
			"action":                postgresRecoveryActionSchema(),
		},
	}
}

func postgresRecoveryAlertsSchema() map[string]any {
	scheduledAction := postgresRecoveryActionSchema()
	scheduledAction["description"] = "Suggested CLI command. Starting a drill requires manage access and user authorization."
	fields := map[string]any{
		"action":             postgresRecoveryActionSchema(),
		"scheduled_checks":   map[string]any{"type": "boolean"},
		"schedule_revision":  map[string]any{"type": "string", "format": "uuid"},
		"failed_check_names": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"scheduled_action":   scheduledAction,
	}
	for _, name := range []string{"alert_id", "condition", "code", "next_action", "archive_id", "run_id", "resolution", "email_status"} {
		fields[name] = map[string]any{"type": "string"}
	}
	for _, name := range []string{"last_success_at", "opened_at", "resolved_at"} {
		fields[name] = map[string]any{"type": "string", "format": "date-time"}
	}
	return map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "properties": fields,
		"required": []string{"alert_id", "condition", "code", "next_action", "opened_at", "email_status"},
	}}
}

func postgresRecoveryRowSchema(detailed bool) map[string]any {
	fields := map[string]any{}
	for _, name := range []string{"database_id", "name", "status", "code", "latest_run_id"} {
		fields[name] = map[string]any{"type": "string"}
	}
	fields["needs_attention"] = map[string]any{"type": "boolean"}
	fields["last_passing_at"] = map[string]any{"type": "string", "format": "date-time"}
	fields["portable_backup"] = postgresRecoveryBackupSchema()
	fields["backup_alerts"] = postgresRecoveryAlertsSchema()
	fields["scheduled_evidence"] = toolSuccessSchema(postgresRestoreDrillCheckTool, detailed)
	fields["scheduled_grace_until"] = map[string]any{"type": "string", "format": "date-time"}
	fields["action"] = postgresRecoveryActionSchema()
	bindingKeys := []string{"app", "app_id", "scope", "binding_id", "environment_key", "state"}
	bindingFields := make(map[string]any, len(bindingKeys))
	for _, name := range bindingKeys {
		bindingFields[name] = map[string]any{"type": "string"}
	}
	fields["bindings"] = map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "required": bindingKeys, "properties": bindingFields,
	}}
	return map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "required": []string{"database_id", "name", "status", "code", "needs_attention", "bindings"},
		"properties": fields,
	}}
}

func postgresBackupPendingDiagnosticsSchema() map[string]any {
	timestamp := map[string]any{"type": "string", "format": "date-time"}
	return map[string]any{
		"type": "object", "required": []string{"reason_code", "observed_at", "follow_up"},
		"properties": map[string]any{
			"reason_code": map[string]any{"type": "string", "enum": []api.BackupSchedulePendingReason{
				api.BackupSchedulePendingEvidenceUnavailable, api.BackupSchedulePendingScheduledStart, api.BackupSchedulePendingScheduleRetry,
				api.BackupSchedulePendingExportQueued, api.BackupSchedulePendingExportRunning, api.BackupSchedulePendingArchiveReady,
				api.BackupSchedulePendingVerificationAdmission, api.BackupSchedulePendingVerificationOccupied, api.BackupSchedulePendingVerificationRetry,
				api.BackupSchedulePendingVerificationQueued, api.BackupSchedulePendingVerificationRestoring,
				api.BackupSchedulePendingVerificationChecking, api.BackupSchedulePendingVerificationCleaningUp,
			}},
			"observed_at": timestamp, "phase_since": timestamp, "last_progress_at": timestamp, "next_retry_at": timestamp,
			"phase_age_seconds": map[string]any{"type": "integer", "minimum": 0},
			"last_progress_code": map[string]any{"type": "string", "enum": []string{
				"plan_applied", "delivery_started", "export_created", "archive_delivered", "verification_admitted", "sql_checked", "cleanup_started",
			}},
			"follow_up": map[string]any{
				"type": "object", "required": []string{"code", "api_path", "command_args"},
				"properties": map[string]any{
					"code":         map[string]any{"type": "string", "enum": []string{"recheck_first_run", "inspect_backup_schedule", "inspect_backup_verification"}},
					"api_path":     map[string]any{"type": "string"},
					"command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
	}
}

func postgresBackupFirstRunFollowUpSchema() map[string]any {
	environmentIDs := map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "uuid"}}
	return map[string]any{
		"type": "object", "required": []string{"code", "command_args"},
		"properties": map[string]any{
			"code": map[string]any{"type": "string", "enum": []string{
				"inspect_backup_verification", "inspect_backup_destination", "inspect_backup_schedule", "plan_backup_refresh", "preview_earlier_backup_schedule",
			}},
			"command_args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"mcp_tool":     map[string]any{"type": "string"},
			"mcp_args": map[string]any{
				"type": "object", "required": []string{"project", "database", "window_utc", "environment_ids"},
				"properties": map[string]any{
					"project":                  map[string]any{"type": "string"},
					"database":                 map[string]any{"type": "string", "format": "uuid"},
					"window_utc":               map[string]any{"type": "string"},
					"minimum_headroom_seconds": map[string]any{"type": "integer", "minimum": 0},
					"environment_ids":          environmentIDs,
				},
			},
		},
	}
}

func backupScheduleRecoveryReceiptSchema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"status"}, "properties": map[string]any{
		"status": map[string]any{"type": "string", "enum": []string{api.BackupScheduleRecoveryNotStarted,
			api.BackupScheduleRecoveryInProgress, api.BackupScheduleRecoveryVerified, api.BackupScheduleRecoveryFailed}},
		"operation_id":        map[string]any{"type": "string", "format": "uuid"},
		"refresh_state":       map[string]any{"type": "string"},
		"started_at":          map[string]any{"type": "string", "format": "date-time"},
		"finished_at":         map[string]any{"type": "string", "format": "date-time"},
		"archive_id":          map[string]any{"type": "string", "format": "uuid"},
		"verification_run_id": map[string]any{"type": "string", "format": "uuid"},
		"error_code":          map[string]any{"type": "string"},
		"webhook_delivery":    backupScheduleWebhookDeliverySchema(),
	}}
}

func backupScheduleWebhookDeliverySchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"app_id", "webhook_id", "status", "attempt"},
		"properties": map[string]any{
			"app_id":      map[string]any{"type": "string", "format": "uuid"},
			"webhook_id":  map[string]any{"type": "string", "format": "uuid"},
			"delivery_id": map[string]any{"type": "string", "format": "uuid"},
			"status": map[string]any{"type": "string", "enum": []api.BackupScheduleFirstRunWebhookDeliveryStatus{
				api.BackupScheduleWebhookWaiting, api.BackupScheduleWebhookQueued, api.BackupScheduleWebhookPending,
				api.BackupScheduleWebhookInFlight, api.BackupScheduleWebhookSucceeded, api.BackupScheduleWebhookFailed,
				api.BackupScheduleWebhookDead, api.BackupScheduleWebhookSkipped, api.BackupScheduleWebhookUnavailable,
			}},
			"attempt":      map[string]any{"type": "integer", "minimum": 0},
			"delivered_at": map[string]any{"type": "string", "format": "date-time"},
		},
	}
}

func environmentPromotionBackupHandoffSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"plan_id", "action", "code"},
		"properties": map[string]any{
			"plan_id":            map[string]any{"type": "string"},
			"action":             map[string]any{"type": "string", "enum": []string{"wait", "retry", "replan", "renew_approval"}},
			"code":               map[string]any{"type": "string"},
			"tool":               map[string]any{"type": "string"},
			"arguments":          map[string]any{"type": "object"},
			"poll_after_seconds": map[string]any{"type": "integer", "minimum": 1},
			"poll_until":         map[string]any{"type": "string", "format": "date-time"},
			"fresh_until":        map[string]any{"type": "string", "format": "date-time"},
			"retry_until":        map[string]any{"type": "string", "format": "date-time"},
		},
	}
}

func backupScheduleRecoveryNextStepSchema() map[string]any {
	text := map[string]any{"type": "string"}
	identifier := map[string]any{"type": "string", "format": "uuid"}
	return map[string]any{
		"type": "object", "required": []string{"code", "api_path", "command_args"},
		"properties": map[string]any{
			"code": map[string]any{"type": "string", "enum": []string{api.BackupScheduleRecoveryPreviewStep,
				api.BackupScheduleRecoveryPollStep, api.BackupScheduleRecoveryInspectStep, api.BackupScheduleRecoveryRecheckStep}},
			"api_path": text, "command_args": map[string]any{"type": "array", "items": text},
			"mcp_tool": text,
			"mcp_args": map[string]any{
				"type": "object", "required": []string{"project", "plan_id", "database"},
				"properties": map[string]any{"project": text, "plan_id": identifier, "database": identifier,
					"check_promotion": map[string]any{"type": "boolean"}},
			},
		},
	}
}

func postgresRestoreDrillEvidenceSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"schedule_revision": map[string]any{"type": "string", "format": "uuid"},
			"check_results": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":     "object",
					"required": []string{"name", "status", "code"},
					"properties": map[string]any{
						"name":   map[string]any{"type": "string"},
						"status": map[string]any{"enum": []string{"pending", "passed", "failed", "error", "not_run"}},
						"code":   map[string]any{"type": "string"},
					},
				},
			},
		},
	}
}
