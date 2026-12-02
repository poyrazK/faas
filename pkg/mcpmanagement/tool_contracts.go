package mcpmanagement

import (
	"bytes"
	"encoding/json"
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
	schema := toolSuccessSchema(name)
	raw, _ := json.Marshal(schema)
	defs := map[string]any{}
	if bytes.Contains(raw, []byte("#/$defs/verification")) {
		// The verification contract names its next step as a recovery.
		defs["verification"] = verificationSchema()
		defs["recovery"] = recoverySchema()
	}
	if bytes.Contains(raw, []byte("#/$defs/recovery")) {
		defs["recovery"] = recoverySchema()
	}
	if len(defs) > 0 {
		schema["$defs"] = defs
	}
	return schema
}

func toolSuccessSchema(name string) map[string]any {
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
	case name == "gregale_get_environment_promotion":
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
	case name == environmentBackupCheckTool:
		props["batch_follow_up"] = map[string]any{
			"type": "object", "required": []string{"code", "eligible_database_count", "command_args", "mcp_tool", "mcp_args"},
			"properties": map[string]any{
				"code":                    map[string]any{"type": "string", "enum": []string{"plan_backup_refresh_batch"}},
				"eligible_database_count": map[string]any{"type": "integer", "minimum": 2},
				"command_args":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"mcp_tool":                map[string]any{"type": "string", "enum": []string{planEnvironmentBackupBatchTool}},
				"mcp_args": map[string]any{
					"type": "object", "required": []string{"project", "environment"},
					"properties": map[string]any{"project": map[string]any{"type": "string"}, "environment": map[string]any{"type": "string"}},
				},
			},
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
		add("array", "workloads", "databases")
	case name == applyEnvironmentBackupBatchTool || name == getEnvironmentBackupBatchTool:
		if name == getEnvironmentBackupBatchTool {
			props["promotion_handoff"] = map[string]any{
				"type": "object", "required": []string{"plan_id", "action", "code"},
				"properties": map[string]any{
					"plan_id":     map[string]any{"type": "string"},
					"action":      map[string]any{"type": "string", "enum": []string{"wait", "retry", "replan", "renew_approval"}},
					"code":        map[string]any{"type": "string"},
					"tool":        map[string]any{"type": "string"},
					"arguments":   map[string]any{"type": "object"},
					"fresh_until": map[string]any{"type": "string", "format": "date-time"},
					"retry_until": map[string]any{"type": "string", "format": "date-time"},
				},
			}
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
	case name == postgresRestoreDrillScheduleTool:
		required = []string{"source_database_id", "enabled", "status", "code", "next_action", "billing"}
		add("string", "source_database_id", "code", "next_action", "billing", "expect_table", "last_run_id")
		add("boolean", "enabled")
		add("integer", "every_seconds")
		add("object", "last_success")
		props["status"] = map[string]any{"type": "string", "enum": []string{"disabled", "scheduled", "blocked"}}
		props["next_due_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["retry_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == listPostgresRecoveryTool:
		required = []string{"project", "project_id", "environment", "environment_id", "evaluated_at", "max_age_seconds", "status", "code", "inventory_complete", "needs_attention_count", "unknown_count", "items"}
		add("string", "project", "project_id", "environment", "environment_id", "app", "code")
		add("number", "max_age_seconds")
		add("integer", "needs_attention_count", "unknown_count")
		add("boolean", "inventory_complete")
		props["status"] = map[string]any{"type": "string", "enum": []string{"ready", "attention", "unknown", "not_applicable"}}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		props["items"] = postgresRecoveryRowSchema()
	case name == postgresRecoveryStatusTool:
		required = []string{"evaluated_at", "max_age_seconds", "database"}
		props["evaluated_at"] = map[string]any{"type": "string", "format": "date-time"}
		add("number", "max_age_seconds")
		props["database"] = map[string]any{"type": "object", "properties": map[string]any{
			"portable_backup": postgresRecoveryBackupSchema(), "alerts": postgresRecoveryAlertsSchema(),
		}}
		props["action"] = postgresRecoveryActionSchema()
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
		props["run"] = toolSuccessSchema(getManagedPostgresMigrationRunTool)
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
		add("string", "plan_id", "action", "account_id", "app", "app_id", "scope", "reason", "traffic_effect", "expires_at")
		add("object", "operation", "source", "local_source", "env_change", "provision")
		if name == "gregale_plan_environment_promotion" {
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
	case strings.HasPrefix(name, "gregale_list_"):
		props["items"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		add("integer", "total", "next_offset")
		add("string", "next_before", "next_cursor")
	case name == "gregale_context":
		required = []string{"profile", "api_base", "read_only", "account", "capabilities", "toolsets"}
		add("object", "account", "request_access")
		add("boolean", "read_only")
		add("string", "profile", "api_base")
	case name == "gregale_create_source_upload":
		add("string", "upload_id", "upload_url", "method", "expires_at", "command", "next")
		add("integer", "max_bytes")
	case name == "gregale_get_plan" || name == "gregale_verify_plan":
		required = []string{"schema_version", "plan_id", "action", "status", "expires_at", "recovery"}
		add("string", "plan_id", "app", "action", "scope", "status", "expires_at")
		props["status"] = map[string]any{"type": "string", "enum": planStatuses}
		props["schema_version"] = map[string]any{"type": "integer", "const": 1}
		props["recovery"] = map[string]any{"$ref": "#/$defs/recovery"}
		props["problem"] = toolErrorSchema()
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
		props["results"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"page", "title", "url", "snippet"}}}
		props["retrieved_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == "gregale_get_docs_page":
		required = []string{"page", "title", "url", "markdown", "headings", "retrieved_at"}
		add("string", "page", "title", "summary", "url", "section", "markdown", "next")
		add("boolean", "truncated", "stale")
		props["headings"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		props["retrieved_at"] = map[string]any{"type": "string", "format": "date-time"}
	case name == "gregale_get_app":
		required = []string{"id", "slug", "status"}
		add("string", "id", "slug", "type", "status", "url", "canonical_url")
		add("integer", "ram_mb", "cpu_millicores", "max_concurrency", "min_instances")
	case name == "gregale_get_deployment":
		required = []string{"id", "app_id", "status"}
		add("string", "id", "app_id", "status", "scope", "kind")
		add("integer", "traffic_percent")
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": true}
	if len(required) != 0 {
		schema["required"] = required
	}
	strengthenResultSchema(name, schema)
	return schema
}

func toolIdempotent(name string, readOnly bool) bool {
	if name == "gregale_plan_task_tool_deploy" || name == "gregale_plan_task_tool_recovery" {
		return true // Read-only reviews create no durable plan or release state.
	}
	if name == "gregale_prepare_uploaded_task_tool_deploy" || name == "gregale_check_uploaded_task_tool_deploy" {
		return true
	}
	if name == "gregale_start_job" || name == "gregale_cancel_job_run" {
		return true // Caller-stable dispatch key, or native repeat-safe cancellation.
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
	root := toolOutputSchema(name)
	if err := validateSchemaValue(toolSuccessSchema(name), value, root); err != nil {
		return invalid("invalid_response", "tool output differs from its schema: "+err.Error())
	}
	return nil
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
	fields := map[string]any{"action": postgresRecoveryActionSchema()}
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

func postgresRecoveryRowSchema() map[string]any {
	fields := map[string]any{}
	for _, name := range []string{"database_id", "name", "status", "code", "latest_run_id"} {
		fields[name] = map[string]any{"type": "string"}
	}
	fields["needs_attention"] = map[string]any{"type": "boolean"}
	fields["last_passing_at"] = map[string]any{"type": "string", "format": "date-time"}
	fields["portable_backup"] = postgresRecoveryBackupSchema()
	fields["backup_alerts"] = postgresRecoveryAlertsSchema()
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
