package mcpmanagement

import (
	"fmt"
	"sort"
	"strings"
)

// Toolsets let a connection list only the tools its agent needs. A client
// loads every listed tool's schema into context on every turn, so a lean
// catalog is cheaper and easier to choose from (ADR-20261026152009).
// Resources and prompts are always listed.
const (
	// ToolsetCore inspects apps and PR previews, deploys a directory, sets
	// variables, and promotes or rolls back: an agent's everyday loop.
	ToolsetCore = "core"
	// ToolsetRelease adds image and Git source releases, service and worker
	// rollouts, named environments and route budgets.
	ToolsetRelease = "release"
	// ToolsetDiagnose adds request, performance, wake, trace and regression
	// diagnostics.
	ToolsetDiagnose = "diagnose"
	// ToolsetProvision adds custom domains, buckets, managed PostgreSQL and
	// crons, including their scoped inventory (ADR-20261103155008).
	ToolsetProvision = "provision"
	// ToolsetOperate adds configuration, restart, scaling, plan recovery and costs.
	ToolsetOperate = "operate"
	// ToolsetExecute runs and inspects existing account-owned jobs locally.
	ToolsetExecute = "execute"
	// ToolsetBuildTools authors local projects or publishes reviewed hosted uploads.
	ToolsetBuildTools = "build-tools"
	// ToolsetRegistry discovers immutable, account-owned published tool versions.
	ToolsetRegistry = "registry"
	// ToolsetInvoke dispatches explicitly approved registered tool versions.
	ToolsetInvoke = "invoke"
	// ToolsetSandbox creates sandbox sessions and runs commands, code and
	// file operations in them (ADR-20261128213000).
	ToolsetSandbox = "sandbox"
	// ToolsetAll explicitly opts into every tool. Core is the default.
	ToolsetAll = "all"
)

// toolsetOf assigns every tool a primary toolset. Shared plan helpers are also
// included in the workflow groups below. TestEveryToolHasAToolset keeps this complete.
var toolsetOf = map[string]string{
	// MCP data tools (ADR-20261129150000): reads beside the PostgreSQL
	// query tools, approval-gated writes with the other operations.
	"gregale_get_data_schema":          ToolsetDiagnose,
	"gregale_get_data_insights":        ToolsetDiagnose,
	"gregale_get_data_agent_activity":  ToolsetDiagnose,
	"gregale_query_data":               ToolsetDiagnose,
	"gregale_call_data_function":       ToolsetDiagnose,
	"gregale_create_data_file_link":    ToolsetDiagnose,
	"gregale_insert_data":              ToolsetOperate,
	"gregale_update_data":              ToolsetOperate,
	"gregale_delete_data":              ToolsetOperate,
	"gregale_call_data_write_function": ToolsetOperate,
	"gregale_restore_data_history":     ToolsetOperate,

	"gregale_invoke_tool":                       ToolsetInvoke,
	"gregale_get_tool_invocation":               ToolsetInvoke,
	"gregale_get_tool_connection":               ToolsetInvoke,
	"gregale_cancel_tool_invocation":            ToolsetInvoke,
	"gregale_search_tools":                      ToolsetRegistry,
	"gregale_describe_tool":                     ToolsetRegistry,
	"gregale_get_tool_template":                 ToolsetBuildTools,
	"gregale_generate_tools_from_openapi":       ToolsetBuildTools,
	"gregale_test_tool":                         ToolsetBuildTools,
	"gregale_plan_uploaded_task_tool_deploy":    ToolsetBuildTools,
	"gregale_prepare_uploaded_task_tool_deploy": ToolsetBuildTools,
	"gregale_get_uploaded_task_tool_bindings":   ToolsetBuildTools,
	"gregale_get_uploaded_task_tool_deploy":     ToolsetBuildTools,
	"gregale_check_uploaded_task_tool_deploy":   ToolsetBuildTools,
	"gregale_plan_task_tool_deploy":             ToolsetBuildTools,
	"gregale_prepare_task_tool_deploy":          ToolsetBuildTools,
	"gregale_check_task_tool_deploy":            ToolsetBuildTools,
	"gregale_get_task_tool_deploy":              ToolsetBuildTools,
	"gregale_get_task_tool_operation":           ToolsetBuildTools,
	"gregale_inspect_task_tool_recovery":        ToolsetBuildTools,
	"gregale_plan_task_tool_recovery":           ToolsetBuildTools,
	"gregale_apply_task_tool_retire":            ToolsetBuildTools,
	"gregale_apply_task_tool_quarantine":        ToolsetBuildTools,
	"gregale_apply_task_tool_restore":           ToolsetBuildTools,
	"gregale_apply_task_tool_deploy":            ToolsetBuildTools,
	"gregale_plan_tool_deploy":                  ToolsetBuildTools,
	"gregale_plan_uploaded_tool_deploy":         ToolsetBuildTools,
	"gregale_apply_tool_deploy":                 ToolsetBuildTools,
	"gregale_get_tool_deploy":                   ToolsetBuildTools,
	"gregale_list_jobs":                         ToolsetExecute,
	"gregale_get_job":                           ToolsetExecute,
	"gregale_start_job":                         ToolsetExecute,
	"gregale_list_job_runs":                     ToolsetExecute,
	"gregale_get_job_run":                       ToolsetExecute,
	"gregale_cancel_job_run":                    ToolsetExecute,
	"gregale_list_job_tasks":                    ToolsetExecute,
	"gregale_get_job_logs":                      ToolsetExecute,
	"gregale_list_artifacts":                    ToolsetExecute,
	"gregale_read_artifact":                     ToolsetExecute,
	"gregale_wait_for_approval":                 ToolsetCore,
	"gregale_agent_activity":                    ToolsetCore,
	"gregale_agent_budget":                      ToolsetCore,
	"gregale_plan_undo":                         ToolsetCore,
	"gregale_apply_undo":                        ToolsetCore,
	"gregale_get_saved_plan":                    ToolsetOperate,
	"gregale_check_plan":                        ToolsetOperate,
	"gregale_list_actions":                      ToolsetOperate,
	"gregale_get_action":                        ToolsetOperate,
	"gregale_get_action_outcome":                ToolsetOperate,
	"gregale_get_environment_plan":              ToolsetRelease,
	"gregale_check_environment_plan":            ToolsetRelease,
	"gregale_list_environment_actions":          ToolsetRelease,
	"gregale_get_environment_action":            ToolsetRelease,
	"gregale_get_environment_action_outcome":    ToolsetRelease,
	"gregale_get_provision":                     ToolsetProvision,
	"gregale_cancel_provision":                  ToolsetProvision,
	"gregale_get_config":                        ToolsetOperate,
	"gregale_list_config_history":               ToolsetOperate,
	"gregale_plan_config_rollback":              ToolsetOperate,
	"gregale_plan_restart":                      ToolsetOperate,
	"gregale_get_restart":                       ToolsetOperate,
	"gregale_plan_scale":                        ToolsetOperate,
	"gregale_apply_operation":                   ToolsetOperate,
	"gregale_plan_run_command":                  ToolsetOperate,
	"gregale_list_command_runs":                 ToolsetOperate,
	"gregale_get_command_run":                   ToolsetOperate,
	"gregale_cancel_command_run":                ToolsetOperate,
	"gregale_plan_dead_letter_replay":           ToolsetOperate,
	"gregale_plan_workflow_recovery":            ToolsetOperate,
	"gregale_plan_monitoring_change":            ToolsetOperate,
	"gregale_acknowledge_incident":              ToolsetOperate,
	"gregale_add_incident_note":                 ToolsetOperate,
	"gregale_get_plan":                          ToolsetOperate,
	"gregale_verify_plan":                       ToolsetOperate,
	"gregale_list_plans":                        ToolsetOperate,
	"gregale_get_costs":                         ToolsetOperate,
	"gregale_list_domains":                      ToolsetProvision,
	"gregale_list_crons":                        ToolsetProvision,
	"gregale_list_secret_syncs":                 ToolsetOperate,
	"gregale_get_secret_sync":                   ToolsetOperate,
	"gregale_run_secret_sync":                   ToolsetOperate,
	"gregale_list_buckets":                      ToolsetProvision,
	"gregale_list_databases":                    ToolsetProvision,
	"gregale_get_storage_bindings":              ToolsetProvision,
	"gregale_plan_cron_change":                  ToolsetProvision,
	"gregale_plan_domain_removal":               ToolsetProvision,
	"gregale_context":                           ToolsetCore,
	"gregale_list_apps":                         ToolsetCore,
	"gregale_get_app":                           ToolsetCore,
	"gregale_get_deployment_check_policy":       ToolsetCore,
	"gregale_list_app_deployments":              ToolsetCore,
	"gregale_get_deployment":                    ToolsetCore,
	"gregale_wait_deployment":                   ToolsetCore,
	"gregale_verify_application_response":       ToolsetCore,
	"gregale_verify_preview":                    ToolsetCore,
	previewInspectionTool:                       ToolsetCore,
	"gregale_request_preview":                   ToolsetCore,
	planPreviewBrowserRetryTool:                 ToolsetRelease,
	applyPreviewBrowserRetryTool:                ToolsetRelease,
	getPreviewBrowserRetryTool:                  ToolsetRelease,
	planDeploymentRebuildTool:                   ToolsetRelease,
	applyDeploymentRebuildTool:                  ToolsetRelease,
	getGitHubPushReleaseTool:                    ToolsetCore,
	verifyGitHubPushReleaseTool:                 ToolsetRelease,
	getReleaseBuildLogsTool:                     ToolsetCore,
	openReleaseTool:                             ToolsetCore,
	getDeploymentRebuildTool:                    ToolsetCore,
	planDeploymentCheckRetryTool:                ToolsetRelease,
	applyDeploymentCheckRetryTool:               ToolsetRelease,
	getDeploymentCheckRetryTool:                 ToolsetCore,
	"gregale_retry_preview_configuration":       ToolsetRelease,
	trackPreviewFixTool:                         ToolsetRelease,
	preparePreviewFixSubmissionTool:             ToolsetRelease,
	listProjectServicesTool:                     ToolsetDiagnose,
	"gregale_get_logs":                          ToolsetCore,
	"gregale_get_metrics":                       ToolsetCore,
	"gregale_get_health":                        ToolsetCore,
	"gregale_search_docs":                       ToolsetCore,
	"gregale_get_docs_page":                     ToolsetCore,
	reportDocsProblemTool:                       ToolsetCore,
	"gregale_list_error_groups":                 ToolsetCore,
	"gregale_get_request_evidence":              ToolsetCore,
	"gregale_plan_local_deploy":                 ToolsetCore,
	"gregale_apply_local_deploy":                ToolsetCore,
	"gregale_plan_env_change":                   ToolsetCore,
	"gregale_apply_env_change":                  ToolsetCore,
	"gregale_verify_production_promotion":       ToolsetCore,
	publishRepairDraftTool:                      ToolsetCore,
	"gregale_promote_deployment":                ToolsetCore,
	"gregale_plan_rollback":                     ToolsetCore,
	"gregale_plan_promotion":                    ToolsetCore,
	"gregale_apply_rollback":                    ToolsetCore,
	"gregale_get_rollback":                      ToolsetCore,
	"gregale_request_secret":                    ToolsetCore,
	"gregale_get_secret_request":                ToolsetCore,
	// Hosted grants deploy code they wrote by upload (ADR-20261026195952).
	"gregale_create_source_upload": ToolsetCore,
	"gregale_plan_upload_deploy":   ToolsetCore,
	"gregale_apply_upload_deploy":  ToolsetCore,
	continueFirstDeployTool:        ToolsetCore,
	listFirstGitPreviewsTool:       ToolsetCore,
	planFirstGitPreviewTool:        ToolsetCore,
	continueFirstGitPreviewTool:    ToolsetCore,
	firstGitProductionTrackingTool: ToolsetCore,
	incidentRepairStatusTool:       ToolsetCore,

	"gregale_list_deployments":            ToolsetRelease,
	"gregale_preflight":                   ToolsetRelease,
	"gregale_plan_deploy":                 ToolsetRelease,
	"gregale_apply_deploy":                ToolsetRelease,
	"gregale_plan_source_deploy":          ToolsetRelease,
	"gregale_plan_workload_rollout":       ToolsetRelease,
	"gregale_apply_workload_rollout":      ToolsetRelease,
	planCanaryAdvanceTool:                 ToolsetDiagnose,
	applyCanaryAdvanceTool:                ToolsetDiagnose,
	planCanaryAbortTool:                   ToolsetDiagnose,
	applyCanaryAbortTool:                  ToolsetDiagnose,
	"gregale_plan_service_abort":          ToolsetRelease,
	"gregale_apply_service_abort":         ToolsetRelease,
	"gregale_get_rollout":                 ToolsetRelease,
	"gregale_watch_rollout":               ToolsetRelease,
	"gregale_list_environments":           ToolsetRelease,
	"gregale_list_flag_experiments":       ToolsetRelease,
	"gregale_get_flag_experiment_results": ToolsetRelease,
	"gregale_list_flags":                  ToolsetRelease,
	aiGatewayTool:                         ToolsetRelease,
	aiComparisonTool:                      ToolsetRelease,
	planAIComparisonTool:                  ToolsetRelease,
	aiTaskCanariesTool:                    ToolsetRelease,
	planAITaskCanaryTool:                  ToolsetRelease,
	aiTaskStudiesTool:                     ToolsetRelease,
	"gregale_plan_flag_change":            ToolsetRelease,
	"gregale_plan_flag_rollback":          ToolsetRelease,
	"gregale_apply_flag_change":           ToolsetRelease,
	"gregale_kill_flag":                   ToolsetRelease,
	"gregale_get_insight_events":          ToolsetDiagnose,
	"gregale_get_insight_funnel":          ToolsetDiagnose,
	"gregale_get_insight_retention":       ToolsetDiagnose,
	"gregale_get_insight_drop_off":        ToolsetDiagnose,
	"gregale_get_insight_paths":           ToolsetDiagnose,
	"gregale_list_insight_accounts":       ToolsetDiagnose,
	"gregale_get_insight_account":         ToolsetDiagnose,
	"gregale_get_insight_requests":        ToolsetDiagnose,
	"gregale_list_insight_cohorts":        ToolsetDiagnose,
	"gregale_list_saved_insights":         ToolsetDiagnose,
	"gregale_run_saved_insight":           ToolsetDiagnose,
	"gregale_get_environment":             ToolsetRelease,
	"gregale_get_release_review":          ToolsetRelease,
	"gregale_plan_environment_promotion":  ToolsetRelease,
	"gregale_apply_environment_promotion": ToolsetRelease,
	"gregale_get_environment_promotion":   ToolsetRelease,
	"gregale_plan_environment_rollback":   ToolsetRelease,
	"gregale_apply_environment_rollback":  ToolsetRelease,
	"gregale_get_route_budgets":           ToolsetRelease,
	"gregale_plan_route_budgets":          ToolsetRelease,
	"gregale_apply_route_budgets":         ToolsetRelease,

	"gregale_get_request":                      ToolsetDiagnose,
	"gregale_list_requests":                    ToolsetDiagnose,
	previewRequestEvidenceTool:                 ToolsetDiagnose,
	checkStagedPreviewRouteTool:                ToolsetDiagnose,
	verifyPreviewRouteTool:                     ToolsetDiagnose,
	getPreviewRouteComparisonTool:              ToolsetDiagnose,
	"gregale_get_request_analytics":            ToolsetDiagnose,
	"gregale_get_request_analytics_timeseries": ToolsetDiagnose,
	"gregale_list_error_requests":              ToolsetDiagnose,
	listIssuesTool:                             ToolsetDiagnose,
	getIssueTool:                               ToolsetDiagnose,
	"gregale_get_profiles":                     ToolsetDiagnose,
	"gregale_get_wake_history":                 ToolsetDiagnose,
	"gregale_get_wake_timeline":                ToolsetDiagnose,
	"gregale_get_debug_coverage":               ToolsetDiagnose,
	"gregale_get_dependency_latency":           ToolsetDiagnose,
	"gregale_get_critical_paths":               ToolsetDiagnose,
	"gregale_compare_deployments":              ToolsetDiagnose,
	"gregale_list_regressions":                 ToolsetDiagnose,
	"gregale_list_fleet_regressions":           ToolsetDiagnose,
	"gregale_plan_regression_action":           ToolsetDiagnose,
	"gregale_apply_regression_action":          ToolsetDiagnose,
	"gregale_get_trace":                        ToolsetDiagnose,
	incidentBundleTool:                         ToolsetDiagnose,
	recheckProductionReleaseTool:               ToolsetDiagnose,
	getProductionReplayTool:                    ToolsetDiagnose,
	compareProductionReplaysTool:               ToolsetDiagnose,
	getProductionComparisonTool:                ToolsetDiagnose,
	getComparisonRepairTool:                    ToolsetDiagnose,
	getComparisonDraftTool:                     ToolsetDiagnose,
	activeProductionRolloutTool:                ToolsetDiagnose,
	listProductionRolloutOutcomesTool:          ToolsetDiagnose,
	getPromotionRepairTool:                     ToolsetDiagnose,
	proposeRepairPatchTool:                     ToolsetDiagnose,
	startRepairPatchTool:                       ToolsetDiagnose,
	revalidateRepairPatchTool:                  ToolsetDiagnose,
	getRepairPatchTool:                         ToolsetDiagnose,
	reviewRepairPatchTool:                      ToolsetDiagnose,
	subscribeRolloutOutcomesTool:               ToolsetDiagnose,
	verifyComparisonPreviewTool:                ToolsetDiagnose,
	"gregale_get_scoped_incident_bundle":       ToolsetDiagnose,
	scanIncidentSignalsTool:                    ToolsetDiagnose,
	releaseDiffTool:                            ToolsetDiagnose,
	"gregale_verify_incident_recovery":         ToolsetDiagnose,
	"gregale_get_running_causes":               ToolsetDiagnose,
	"gregale_list_instances":                   ToolsetDiagnose,
	"gregale_get_routes":                       ToolsetDiagnose,
	"gregale_get_operational_summary":          ToolsetDiagnose,
	"gregale_get_queue_state":                  ToolsetDiagnose,
	"gregale_list_dead_letters":                ToolsetDiagnose,
	"gregale_list_workflow_runs":               ToolsetDiagnose,
	"gregale_get_workflow_run":                 ToolsetDiagnose,
	"gregale_list_workflow_attention":          ToolsetDiagnose,
	"gregale_list_alerts":                      ToolsetDiagnose,
	"gregale_get_slo_status":                   ToolsetDiagnose,
	"gregale_list_synthetics":                  ToolsetDiagnose,
	"gregale_list_incidents":                   ToolsetDiagnose,
	"gregale_get_incident":                     ToolsetDiagnose,
	"gregale_get_postgres_schema":              ToolsetDiagnose,
	"gregale_query_postgres":                   ToolsetDiagnose,
	"gregale_get_postgres_activity":            ToolsetDiagnose,
	diagnosePostgresTool:                       ToolsetDiagnose,
	postgresIncidentTool:                       ToolsetDiagnose,
	postgresSessionTool:                        ToolsetDiagnose,
	postgresPromotionVerificationTool:          ToolsetDiagnose,
	postgresWriterEvidenceTool:                 ToolsetDiagnose,
	postgresPromotionTimelineTool:              ToolsetDiagnose,
	postgresRestoreDrillsTool:                  ToolsetDiagnose,
	postgresRestoreDrillCheckTool:              ToolsetDiagnose,
	postgresBackupVerificationTool:             ToolsetDiagnose,
	environmentBackupCheckTool:                 ToolsetDiagnose,
	environmentBackupAlertsTool:                ToolsetDiagnose,
	environmentBackupSchedulePreviewTool:       ToolsetDiagnose,
	projectBackupScheduleImpactTool:            ToolsetDiagnose,
	projectBackupScheduleRecommendationsTool:   ToolsetDiagnose,
	projectBackupScheduleChangePlanTool:        ToolsetDiagnose,
	projectBackupScheduleIssuesTool:            ToolsetDiagnose,
	projectBackupScheduleHistoryTool:           ToolsetDiagnose,
	projectBackupScheduleRecoveryStatusTool:    ToolsetDiagnose,
	projectBackupScheduleRecoveryTool:          ToolsetDiagnose,
	projectBackupScheduleFirstRunTool:          ToolsetDiagnose,
	environmentBackupCoverageTool:              ToolsetDiagnose,
	planEnvironmentBackupBatchTool:             ToolsetOperate,
	applyEnvironmentBackupBatchTool:            ToolsetOperate,
	getEnvironmentBackupBatchTool:              ToolsetOperate,
	planPostgresBackupRefreshTool:              ToolsetOperate,
	applyPostgresBackupRefreshTool:             ToolsetOperate,
	getPostgresBackupRefreshTool:               ToolsetOperate,
	postgresBackupCheckTool:                    ToolsetDiagnose,
	postgresRestoreDrillScheduleTool:           ToolsetDiagnose,
	postgresRestoreDrillSchedulePlanTool:       ToolsetDiagnose,
	postgresRecoveryStatusTool:                 ToolsetDiagnose,
	listPostgresRecoveryTool:                   ToolsetDiagnose,
	postgresRestoreDrillPlanTool:               ToolsetDiagnose,
	postgresAppRehearsalCheckTool:              ToolsetDiagnose,
	postgresAppRehearsalStatusTool:             ToolsetDiagnose,
	postgresAppRehearsalPlanTool:               ToolsetDiagnose,
	postgresRestoreSwitchPreviewTool:           ToolsetDiagnose,
	postgresRestoreSwitchStatusTool:            ToolsetDiagnose,
	postgresCapacityTool:                       ToolsetDiagnose,
	getPostgresMigrationStatusTool:             ToolsetDiagnose,
	getManagedPostgresMigrationRunTool:         ToolsetDiagnose,
	getPostgresMigrationPullRequestTool:        ToolsetDiagnose,
	"gregale_list_edge_rules":                  ToolsetDiagnose,
	"gregale_get_edge_activity":                ToolsetDiagnose,
	"gregale_list_objects":                     ToolsetDiagnose,
	"gregale_read_object":                      ToolsetDiagnose,
	"gregale_list_previews":                    ToolsetRelease,
	previewReviewTool:                          ToolsetRelease,
	"gregale_plan_preview_change":              ToolsetRelease,
	"gregale_list_workflow_tests":              ToolsetRelease,
	"gregale_run_workflow_tests":               ToolsetRelease,
	"gregale_plan_edge_rule_change":            ToolsetOperate,
	"gregale_list_event_subscriptions":         ToolsetDiagnose,
	"gregale_get_event_subscription_health":    ToolsetDiagnose,
	"gregale_list_event_deliveries":            ToolsetDiagnose,
	"gregale_list_event_recoveries":            ToolsetDiagnose,
	"gregale_list_audit_events":                ToolsetDiagnose,
	"gregale_plan_event_change":                ToolsetOperate,
	"gregale_list_api_consumers":               ToolsetOperate,
	"gregale_get_mcp_seller_stats":             ToolsetOperate,
	"gregale_get_mcp_server_status":            ToolsetOperate,
	"gregale_get_api_consumer":                 ToolsetOperate,
	"gregale_plan_api_consumer_change":         ToolsetOperate,
	"gregale_get_spend_forecast":               ToolsetOperate,
	"gregale_list_budgets":                     ToolsetOperate,
	"gregale_plan_budget_change":               ToolsetOperate,
	"gregale_apply_budget_change":              ToolsetOperate,
	"gregale_search_logs":                      ToolsetDiagnose,
	"gregale_get_log_facets":                   ToolsetDiagnose,
	"gregale_list_log_drains":                  ToolsetDiagnose,
	"gregale_get_log_drain_health":             ToolsetDiagnose,
	"gregale_list_notification_channels":       ToolsetOperate,
	"gregale_test_notification_channel":        ToolsetOperate,
	"gregale_list_org_members":                 ToolsetOperate,
	"gregale_plan_experiment_change":           ToolsetRelease,
	"gregale_apply_reviewed_change":            ToolsetRelease,
	"gregale_list_event_schemas":               ToolsetDiagnose,
	"gregale_plan_event_schema_registration":   ToolsetOperate,
	"gregale_save_workflow_draft":              ToolsetRelease,
	"gregale_plan_workflow_publish":            ToolsetRelease,
	"gregale_diagnose_domain":                  ToolsetDiagnose,

	"gregale_plan_domain":     ToolsetProvision,
	"gregale_plan_bucket":     ToolsetProvision,
	"gregale_plan_postgres":   ToolsetProvision,
	"gregale_plan_redis":      ToolsetProvision,
	"gregale_auth_setup":      ToolsetProvision,
	"gregale_auth_status":     ToolsetProvision,
	"gregale_get_auth_config": ToolsetProvision,
	"gregale_plan_cron":       ToolsetProvision,
	"gregale_check_domain":    ToolsetProvision,
	"gregale_apply_provision": ToolsetProvision,

	// ADR-20261122220000 verification contracts.
	"gregale_validate_verification_contract":    ToolsetRelease,
	"gregale_get_verification_contract":         ToolsetRelease,
	"gregale_plan_verification_contract_change": ToolsetRelease,
	"gregale_get_route_resources":               ToolsetDiagnose,
	"gregale_list_route_splits":                 ToolsetOperate,
	"gregale_plan_route_split":                  ToolsetOperate,
}

func toolsetIncludes(name, selected string) bool {
	if toolsetOf[name] == selected {
		return true
	}
	switch name {
	case "gregale_verify_application_response":
		return selected == ToolsetRelease
	case "gregale_create_source_upload":
		return selected == ToolsetBuildTools
	case "gregale_get_route_resources":
		// The operate toolset plans route splits from this read.
		return selected == ToolsetOperate
	case "gregale_list_actions", "gregale_get_action":
		return selected == ToolsetCore || selected == ToolsetRelease || selected == ToolsetDiagnose || selected == ToolsetProvision
	case "gregale_get_saved_plan", "gregale_check_plan", "gregale_get_action_outcome":
		return selected == ToolsetCore || selected == ToolsetRelease || selected == ToolsetDiagnose
	case "gregale_get_plan", "gregale_list_plans", "gregale_verify_plan":
		return selected == ToolsetCore || selected == ToolsetRelease || selected == ToolsetProvision
	case "gregale_get_restart", previewReviewTool:
		return selected == ToolsetCore
	case "gregale_get_request_evidence", "gregale_get_health", "gregale_get_rollback", "gregale_get_logs":
		return selected == ToolsetDiagnose
	case "gregale_get_secret_request":
		// It follows the page on which the owner enters an agent's model key.
		return selected == ToolsetWebAgents
	case "gregale_apply_operation":
		return selected == ToolsetProvision
	case "gregale_apply_reviewed_change":
		return selected == ToolsetOperate
	}
	return false
}

// ToolsetOf reports the toolset of a management tool the server defines,
// including tools only a hosted connection registers.
func ToolsetOf(name string) (string, bool) {
	set, ok := toolsetOf[name]
	return set, ok
}

// ParseToolsets reads a comma-separated toolset list such as "core,diagnose".
// An omitted selection uses core. All remains an explicit, durable selection.
func ParseToolsets(spec string) ([]string, error) {
	if spec = strings.TrimSpace(spec); spec == "" {
		return []string{ToolsetCore}, nil
	}
	seen := map[string]bool{}
	all := false
	for _, name := range strings.Split(spec, ",") {
		switch name = strings.TrimSpace(name); name {
		case ToolsetAll:
			all = true
		case ToolsetCore, ToolsetRelease, ToolsetDiagnose, ToolsetProvision, ToolsetOperate, ToolsetExecute, ToolsetBuildTools, ToolsetRegistry, ToolsetInvoke, ToolsetSandbox, ToolsetSandboxTools, ToolsetMissions, ToolsetWebAgents:
			seen[name] = true
		default:
			return nil, fmt.Errorf("unknown toolset %q; use core, release, diagnose, provision, operate, execute, build-tools, registry, invoke, sandbox, sandbox-tools, missions, web-agents or all", name)
		}
	}
	if all {
		return []string{ToolsetAll}, nil
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// A browser connection may narrow its catalog, never expand the operator's
// configured maximum. Nil selects a focused default; an empty effective set is
// deliberately distinct from nil when an operator later removes a toolset.
func connectionToolsets(spec string, maximum []string) ([]string, error) {
	if strings.TrimSpace(spec) == "" {
		return defaultConnectionToolsets(maximum), nil
	}
	selected, err := ParseToolsets(spec)
	if err != nil {
		return nil, err
	}
	if hasAllToolsets(selected) {
		if maximum != nil && !hasAllToolsets(maximum) {
			return append([]string{}, maximum...), nil
		}
		return selected, nil
	}
	if maximum != nil && !hasAllToolsets(maximum) {
		for _, set := range selected {
			found := false
			for _, allowed := range maximum {
				if set == allowed {
					found = true
				}
			}
			if !found {
				return nil, fmt.Errorf("toolset %s is unavailable on this server", set)
			}
		}
	}
	return selected, nil
}

func effectiveToolsets(selected, maximum []string) []string {
	if selected == nil {
		return defaultConnectionToolsets(maximum)
	}
	if maximum == nil || hasAllToolsets(maximum) {
		return selected
	}
	if hasAllToolsets(selected) {
		return append([]string{}, maximum...)
	}
	out := []string{}
	for _, set := range selected {
		for _, allowed := range maximum {
			if set == allowed {
				out = append(out, set)
				break
			}
		}
	}
	return out
}

func hasAllToolsets(sets []string) bool {
	for _, set := range sets {
		if set == ToolsetAll {
			return true
		}
	}
	return false
}

func defaultConnectionToolsets(maximum []string) []string {
	if maximum == nil || hasAllToolsets(maximum) {
		return []string{ToolsetCore}
	}
	for _, set := range maximum {
		if set == ToolsetCore {
			return []string{ToolsetCore}
		}
	}
	return append([]string{}, maximum...)
}

// toolListed reports whether the connection's toolsets include name.
func (m *management) toolListed(name string) bool {
	if m.sandboxToolList.has(name) {
		// A sandbox tool listed under its own name is a call of it.
		name = callSandboxToolTool
	}
	if name == findToolsName {
		// Listed only when the catalog is deferred (tool_catalog.go).
		return m.catalog.deferring
	}
	if m.opts.agentKey && m.opts.AllowedApps != nil {
		// App-bound native credentials deliberately cannot enumerate global
		// inventory or operate on project/environment registries.
		switch name {
		case listProjectServicesTool, postgresWriterEvidenceTool, environmentBackupCheckTool, environmentBackupAlertsTool, environmentBackupCoverageTool, environmentBackupSchedulePreviewTool, projectBackupScheduleImpactTool, projectBackupScheduleRecommendationsTool, projectBackupScheduleChangePlanTool, projectBackupScheduleHistoryTool, projectBackupScheduleIssuesTool, projectBackupScheduleFirstRunTool, projectBackupScheduleRecoveryTool, projectBackupScheduleRecoveryStatusTool, "gregale_list_deployments", "gregale_list_environments", "gregale_get_environment", "gregale_get_release_review", "gregale_plan_environment_promotion", "gregale_apply_environment_promotion", "gregale_get_environment_promotion", "gregale_plan_environment_rollback", "gregale_apply_environment_rollback", "gregale_plan_domain", "gregale_check_domain", "gregale_plan_cron", "gregale_plan_cron_change", "gregale_plan_domain_removal":
			return false
		}
	}
	if hasAllToolsets(m.opts.Toolsets) {
		return true
	}
	if _, ok := toolsetOf[name]; !ok {
		return false
	}
	for _, selected := range m.opts.Toolsets {
		if toolsetIncludes(name, selected) {
			if name == "gregale_create_source_upload" && selected == ToolsetBuildTools && m.toolBuildingAccess() != nil {
				continue
			}
			return true
		}
	}
	return false
}
