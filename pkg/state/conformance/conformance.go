// Package conformance contains the behavioral contract shared by the two
// state.Store implementations. Every driver runs the same cases against a
// fresh store so a MemStore-only fix cannot drift from the PostgreSQL path.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/publicstatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// Open creates a clean store for one subtest. The callback owns any database
// pool and should register cleanup with t when the store is PostgreSQL-backed.
type Open func(t *testing.T) state.Store

// Fixture is the common account/app/deployment/node shape used by the
// conformance cases. Seed creates it through Store methods only, so both
// implementations exercise the same public boundary.
type Fixture struct {
	Store      state.Store
	Ctx        context.Context
	Account    state.Account
	App        state.App
	Deployment state.Deployment
	Node       state.ComputeNode
}

// Run executes the shared state.Store contract. Keep each case independent:
// state tests intentionally mutate rows to make divergence visible.
//
// Assert ABSOLUTE expected values, never merely that the two stores agree.
// The live-state readers were broken identically in both implementations —
// uppercase state literals in PgStore's SQL and in MemStore's
// isInstanceStateLive — so both returned zero and an agreement check would
// have passed. Only "three live instances must count as three" caught it.
func Run(t *testing.T, open Open) {
	t.Helper()
	tests := []struct {
		name string
		fn   func(*testing.T, *Fixture)
	}{
		{"operator_alert_triage_and_retention_are_durable", testOperatorAlertTriageRetention},
		{"operator_evidence_projections_are_exact", testOperatorEvidenceProjections},
		{"operator_actions_reach_the_audit_log_under_the_operator", testOperatorActionsReachAuditLog},
		{"operator_events_list_newest_first_with_a_literal_prefix", testOperatorEventsNewestFirst},
		{"operator_queue_count_excludes_running_and_terminal_builds", testOperatorQueuedBuildsCount},
		{"operator_queue_snapshot_preserves_wait_across_requeue", testOperatorBuildQueueSnapshot},
		{"operator_build_recovery_snapshot_preserves_cleanup_age", testOperatorBuildRecoverySnapshot},
		{"app_limits_are_persisted_for_each_plan", testAppLimits},
		{"app_secret_delivery_is_version_fenced", testAppSecretDeliveryVersionFence},
		{"app_secret_class_survives_legacy_writes", testAppSecretClassSurvivesLegacyWrites},
		{"app_secret_runtime_reload_is_version_fenced", testAppSecretRuntimeReloadVersionFence},
		{"app_secret_runtime_process_generation_is_fenced", testAppSecretRuntimeProcessGenerationFence},
		{"sidecar_secret_reload_signal_controls_target_support", testSidecarSecretReloadSignal},
		{"non_uuid_invocation_identity_is_unowned", testNonUUIDInvocationIdentityIsUnowned},
		{"deployment_secret_reload_signal_survives_read", testDeploymentSecretReloadSignalSurvivesRead},
		{"deployment_before_checkpoint_hook_survives_read", testDeploymentBeforeCheckpointHookSurvivesRead},
		{"rollback_on_5xx_candidates_track_the_opt_in", testRollbackOn5xxCandidates},
		{"reverted_release_is_not_a_rollback_target", testRevertedReleaseIsNotARollbackTarget},
		{"config_revisions_and_guards_track_each_write", testConfigRevisionsAndGuards},
		{"config_restore_is_atomic_and_compares_observed_state", testAtomicConfigRestore},
		{"config_restore_guard_commits_secrets_and_outcome", testAtomicGuardRestore},
		{"config_guard_cursor_visits_later_guards", testConfigGuardCursor},
		{"automatic_rollback_keeps_a_newer_release", testAutomaticRollbackCurrent},
		{"post_release_watch_candidates_follow_the_newest_release", testPostReleaseWatchCandidates},
		{"release_freezes_limit_list_and_lift", testReleaseFreezes},
		{"org_release_freezes_keep_to_their_owner", testOrgReleaseFreezes},
		{"edge_rule_targeted_reads_return_only_what_they_name", testEdgeRuleTargetedReads},
		{"release_gates_round_trip_and_follow_their_slo", testReleaseGates},
		{"release_gate_probes_count_per_gate_revision_and_minute", testReleaseGateProbes},
		{"release_approvals_policy_and_one_decision_per_person", testReleaseApprovals},
		{"release_approval_events_once_due_and_retried", testReleaseApprovalEvents},
		{"scheduled_releases_one_pending_and_start_in_the_traffic_change", testScheduledReleases},
		{"database_switches_one_active_leased_and_undone_releases", testDatabaseSwitches},
		{"database_switch_cancel_hold_and_account_cap", testDatabaseSwitchCancelHoldAndAccountCap},
		{"app_secret_revocation_ack_survives_secret_deletion", testAppSecretRevocationAckSurvivesDeletion},
		{"custom_metrics_cap_applies_to_new_names_only", testCustomMetricsContract},
		{"custom_metric_deltas_accumulate", testCustomMetricDeltaContract},
		{"custom_metric_series_aggregate", testCustomMetricSeriesContract},
		{"scaling_policy_survives_a_store_round_trip", testScalingPolicyRoundTrip},
		{"queued_build_claim_is_exactly_once", testQueuedBuildClaimIsExactlyOnce},
		{"targeted_build_claim_fences_a_second_claimer", testTargetedBuildClaimFencesASecondClaimer},
		{"build_claim_fairness_prefers_the_quiet_account", testBuildClaimFairnessPrefersTheQuietAccount},
		{"alert_fire_claim_is_idempotent_by_key", testAlertFireClaimIsIdempotentByKey},
		{"app_deletion_claim_is_concurrently_idempotent", testAppDeletionClaimIsConcurrentlyIdempotent},
		{"end_app_delete_grace_frees_slug_for_owner", testEndAppDeleteGraceFreesSlugForOwner},
		{"webhook_delivery_claim_fences_replays", testWebhookDeliveryClaimFencesReplays},
		{"operator_intent_claim_is_exactly_once", testOperatorIntentClaimIsExactlyOnce},
		{"cli_auth_code_claim_binds_one_account", testCliAuthCodeClaimBindsOneAccount},
		{"failing_cron_pauses_and_queues_notice", testFailingCronPausesAndQueuesNotice},
		{"platform_alert_notice_queue_dedupes", testPlatformAlertNoticeQueueDedupes},
		{"app_protection_enrollment_and_objects", testAppProtectionEnrollmentAndObjects},
		{"app_protection_reconcile_claims", testAppProtectionReconcileClaims},
		{"protection_health_probe_claims", testProtectionHealthProbeClaims},
		{"platform_probe_wake_ledger", testPlatformProbeWakeLedger},
		{"cli_auth_loopback_claim_rebinds_device", testCliAuthLoopbackClaimRebindsDevice},
		{"cli_auth_device_code_needs_its_verifier", testCliAuthDeviceCodeNeedsItsVerifier},
		{"cli_auth_requester_is_recorded_until_approval", testCliAuthRequesterIsRecordedUntilApproval},
		{"due_webhook_delivery_claim_respects_schedule_and_limit", testDueWebhookDeliveryClaimRespectsScheduleAndLimit},
		{"webhook_delivery_attempts_health_retention_and_storage", testWebhookDeliveryAttemptsHealthRetentionAndStorage},
		{"account_release_webhook_quota_and_cross_app_pagination", testAccountReleaseWebhookQuotaAndPagination},
		{"fire_now_request_claim_is_exactly_once", testFireNowRequestClaimIsExactlyOnce},
		{"fire_now_claim_respects_node_ownership_and_handoff", testFireNowNodeOwnershipAndHandoff},
		{"manual_command_cron_fire_now_is_idempotent_and_keeps_schedule_cursor", testManualCommandCronFireNow},
		{"runtime_config_operation_claim_is_exactly_once", testRuntimeConfigOperationClaimIsExactlyOnce},
		{"egress_circuit_desired_state_is_durable_or_explicitly_unsupported", testEgressCircuitDesiredState},
		{"runtime_config_apply_receipts_never_regress", testRuntimeConfigApplyReceiptsNeverRegress},
		{"trigger_record_claim_is_bounded_and_scoped", testTriggerRecordClaimIsBoundedAndScoped},
		{"vmmd_upsert_preserves_operator_state", testVmmdUpsertPreservesOperatorState},
		{"deployment_live_pointer_swaps_atomically", testDeploymentLivePointer},
		{"github_deployment_promotion_fences_stale_revisions", testGitHubDeploymentPromotionFence},
		{"github_deployment_connections_are_shared_and_login_is_exclusive", testGitHubDeploymentConnections},
		{"git_driven_deployment_promotion_is_scope_and_revision_fenced", testGitDrivenDeploymentPromotionFence},
		{"image_deployment_promotion_is_scope_and_revision_fenced", testImageDeploymentPromotionFence},
		{"image_runtime_profile_is_persisted_before_prime", testImageRuntimeProfile},
		{"observed_workload_class_without_a_proof", testObservedWorkloadClass},
		{"source_runtime_profile_records_a_healthcheck_verdict", testSourceRuntimeProfileHealthcheck},
		{"rollback_prepare_preserves_current_live", testPrepareDeploymentRollback},
		{"service_rollout_abort_handoff_is_durable", testServiceRolloutAbortHandoff},
		{"service_recovery_claim_and_retry_are_durable", testServiceRecoveryClaims},
		{"service_recovery_candidates_are_active_owned_and_bounded", testServiceRecoveryCandidates},
		{"worker_recovery_claim_and_retry_are_durable", testWorkerRecoveryClaims},
		{"worker_recovery_observations_are_fenced_and_copied", testWorkerRecoveryObservations},
		{"worker_recovery_diagnostics_are_owned_fresh_and_eligible", testWorkerRecoveryDiagnostics},
		{"worker_recovery_candidates_are_active_owned_and_bounded", testWorkerRecoveryCandidates},
		{"worker_recovery_discovers_captured_environments", testWorkerRecoveryCapturedEnvironment},
		{"worker_recovery_discovers_unfinished_mode_cleanup", testWorkerRecoveryModeCleanup},
		{"worker_recovery_clone_inventory_preserves_runtime_authority", testWorkerRecoveryCloneInventory},
		{"mcp_readiness_clone_inventory_requires_isolation_and_resets_runtime", testMCPReadinessCloneInventory},
		{"ownership_recovery_pages_are_scoped_exclusive_and_bounded", testOwnershipRecoveryPages},
		{"ownership_recovery_transfer_fences_health_cooldown_and_peers", testOwnershipRecoveryTransfer},
		{"scenario_rehearsal_reads_for_unenrolled_app", testScenarioRehearsalReadsForUnenrolledApp},
		{"rehearsal_apps_leave_account_alerts", testRehearsalAppsLeaveAccountAlerts},
		{"rehearsal_app_logs_stay_inside_the_run", testRehearsalAppLogsStayInsideTheRun},
		{"log_drains_deliver_only_what_the_plan_covers", testLogDrainsDeliverOnlyWhatThePlanCovers},
		{"rehearsal_apps_never_poll_real_brokers", testRehearsalAppsNeverPollRealBrokers},
		{"rehearsal_crons_never_fire_from_the_clock", testRehearsalCronsNeverFireFromTheClock},
		{"rehearsal_apps_receive_no_account_events", testRehearsalAppsReceiveNoAccountEvents},
		{"usage_rollup_merges_minutes", testUsageRollup},
		{"archived_logs_are_scoped_to_the_owning_app", testInstanceLogsOwnedByApp},
		{"account_erasure_snapshots_archived_log_instances", testLogArchiveErasure},
		{"invalid_instance_state_is_rejected", testInvalidInstanceState},
		{"live_state_readers_count_running_instances", testLiveStateReaders},
		{"live_instance_list_follows_app_ownership", testLiveInstanceListOwnership},
		{"live_instances_by_node_are_the_nodes_live_rows", testLiveInstancesByNode},
		{"resident_instances_on_node_are_the_vms_it_holds", testResidentInstancesOnNode},
		{"org_access_fences_and_org_projects", testOrgAccessAndOrgProjects},
		{"frozen_instance_holds_ram_without_concurrency", testFrozenInstanceState},
		{"beta_first_success_includes_parked_instances", testBetaFirstSuccess},
		{"account_credits_issue_list_and_consume", testAccountCredits},
		{"billing_identity_is_provider_qualified", testBillingIdentity},
		{"invoice_refunds_are_cumulative_and_idempotent", testInvoiceRefunds},
		{"invoice_history_import_is_insert_only_and_atomic", testInvoiceHistoryImport},
		{"invoice_detail_refresh_is_revision_fenced", testInvoiceDetailRefresh},
		{"billing_usage_delivery_is_provider_qualified", testBillingUsageDelivery},
		{"internal_egress_subtracts_once_and_carries", testInternalEgressSubtraction},
		{"internal_egress_baselines_when_switched_on_midway", testInternalEgressBaselineMidway},
		{"paddle_overage_window_existence_is_durable", testPaddleOverageWindowExistence},
		{"overage_cap_distinguishes_zero_from_unset", testOverageCap},
		{"overage_cap_default_follows_the_plan", testOverageCapDefaultFollowsThePlan},
		{"organization_billing_subject_has_its_own_spend_cap", testOrgSpendCap},
		{"pending_billing_skips_free_subjects", testPendingBillingSkipsFreeSubjects},
		{"account_lifecycle_leaves_the_dunning_ladder", testAccountLifecycleLeavesTheDunningLadder},
		{"dunning_deletion_is_scheduled_and_paid_back", testDunningDeletionIsScheduledAndPaidBack},
		{"nonpayment_marker_survives_the_quota_stop", testNonpaymentMarkerSurvivesTheQuotaStop},
		{"plan_fit_notice_round_trip", testPlanFitNoticeRoundTrip},
		{"self_service_deletion_only_from_active", testSelfServiceDeletionOnlyFromActive},
		{"app_restore_honours_quota", testAppRestoreHonoursQuota},
		{"app_restore_keeps_crons", testAppRestoreKeepsCrons},
		{"service_address_index_is_account_scoped_stable_and_never_reused_early", testServiceAddressIndexAllocation},
		{"compute_node_service_address_readiness_is_sticky_and_clearable", testComputeNodeServiceAddressReady},
		{"service_address_caller_is_gated_on_node_readiness", testServiceAddressCallerByHostIP},
		{"removed_member_can_rejoin", testRemovedMemberCanRejoin},
		{"account_release_webhook_follows_org_access", testAccountReleaseWebhookFollowsOrgAccess},
		{"departed_member_integrations_pause", testDepartedMemberIntegrationsPause},
		{"object_storage_timeline_fence", testObjectStorageTimelineFence},
		{"audit_log_anchors_seal_and_verify", testAuditLogAnchors},
		{"api_key_requires_scopes", testAPIKeyRequiresScopes},
		{"login_token_single_use_and_expiry", testLoginTokenSingleUseAndExpiry},
		{"email_verification_token_single_use_and_expiry", testEmailVerificationTokenSingleUseAndExpiry},
		{"session_revocation_is_account_scoped", testSessionRevocationIsAccountScoped},
		{"delete_api_key_is_account_scoped", testDeleteAPIKeyIsAccountScoped},
		{"mfa_disable_request_single_use", testMFADisableRequestSingleUse},
		{"deploy_token_authentication", testDeployTokenAuthentication},
		{"api_key_rotation_grace", testAPIKeyRotationGrace},
		{"mcp_login_key_slides_on_use", testMCPLoginKeySlides},
		{"consumer_key_lookup_is_app_scoped", testConsumerKeyLookupIsAppScoped},
		{"app_secret_scope_and_class", testAppSecretScopeAndClass},
		{"oidc_empty_subject_pattern_binds_nothing", testOIDCEmptySubjectPatternBindsNothing},
		{"oidc_repository_binding_resolution", testOIDCRepositoryBindingResolution},
		{"oidc_repository_ids_for_subject", testOIDCRepositoryIDsForSubject},
		{"oidc_project_repository_bindings", testOIDCProjectRepositoryBindings},
		{"cron_quota_trips_at_the_per_app_limit", testCronQuota},
		{"project_reconcile_preserves_multiple_crons", testProjectReconcileMultipleCrons},
		{"project_reconcile_adopts_cli_function_app", testProjectReconcileAdoptsFunctionApp},
		{"project_binding_update_is_scoped", testProjectBindingUpdate},
		{"project_environment_registry_is_scoped_and_protected", testProjectEnvironmentRegistry},
		{"project_environment_route_policy_is_scoped_and_replaceable", testProjectEnvironmentRoutePolicy},
		{"project_environment_edge_policy_is_scoped_and_replaceable", testProjectEnvironmentEdgePolicy},
		{"project_environment_promotion_release_graph_checkpoints_are_durable", testProjectEnvironmentPromotionReleaseGraphCheckpoints},
		{"export_history_pagination_is_stable", testExportHistoryPagination},
		{"latest_deployment_per_app_is_scoped_and_stable", testLatestDeploymentPerApp},
		{"apps_with_live_deployments_are_scoped_and_filter_non_live", testAppsWithLiveDeployment},
		{"deployment_revisions_are_monotonic_and_addressable", testDeploymentRevisions},
		{"operator_deployment_listing_is_scoped_and_bounded", testOperatorDeploymentListing},
		{"deployment_failures_are_explained", testDeploymentFailuresAreExplained},
		{"deployment_outcomes_exclude_customer_caused_failures", testDeploymentOutcomesExcludeCustomerCausedFailures},
		{"deployment_outcomes_attribute_app_answers_and_retries", testDeploymentOutcomesAttributeAppAnswersAndRetries},
		{"deployment_served_before_tracks_traffic", testDeploymentServedBefore},
		{"outpaced_release_is_superseded_before_its_command", testSupersedeOutpacedRelease},
		{"release_commands_run_one_at_a_time_per_scope", testReleaseCommandOrder},
		{"outpaced_queued_release_command_is_cancelled", testOutpacedQueuedReleaseCancelled},
		{"active_job_runs_are_scoped_and_terminal_safe", testActiveJobRuns},
		{"pending_invocation_cancel_returns_authoritative_state", testPendingInvocationCancel},
		{"keyed_invocation_replacement_and_completion_are_fenced", testKeyedInvocationReplacementAndCompletion},
		{"async_invocation_history_is_scoped_filtered_and_paginated", testAsyncInvocationHistory},
		{"delayed_task_listing_is_scoped_filtered_and_paginated", testDelayedTaskListing},
		{"queue_binding_state_is_scoped_by_name", testQueueBindingState},
		{"queue_demand_uses_captured_environment", testQueueDemandScope},
		{"worker_pool_history_is_generation_scoped", testWorkerPoolHistory},
		{"worker_account_capacity_is_shared_and_released", testWorkerAccountCapacity},
		{"worker_admission_identity_cannot_be_reinterpreted", testWorkerAdmissionIdentity},
		{"queue_binding_consumer_publication_is_atomic", testQueueBindingConsumerPublication},
		{"queue_binding_environment_identity_is_scoped_and_retained", testQueueBindingEnvironmentIdentity},
		{"queue_binding_retirement_holds_work_and_retains_receipts", testQueueBindingRetirement},
		{"queue_binding_identity_survives_rename_replacement_and_replay", testInvocationQueueBindingIdentity},
		{"queue_dead_letter_replay_rearms_original_receipt", testQueueReplayReceipt},
		{"completed_queue_payloads_are_trimmed_after_their_retention", testQueuePayloadTrim},
		{"trigger_record_states_by_items", testTriggerRecordStatesByItems},
		{"trigger_record_claims_renew_while_dispatching", testTriggerRecordClaimRenewal},
		{"trigger_record_operator_verbs_are_scoped", testTriggerRecordOperatorScope},
		{"queue_dead_letter_message_is_one_entry", testQueueDeadLetterSingleEntry},
		{"queue_consumer_and_trigger_share_account_quota", testQueueConsumerAccountQuota},
		{"invocation_claim_preserves_stored_cap", testInvocationClaimPreservesStoredCap},
		{"invocation_retry_releases_reserved_slot", testInvocationRetryReleasesReservedSlot},
		{"invocation_environment_survives_membership_retry_and_replay", testInvocationDeploymentScope},
		{"keyed_invocation_environment_identity_is_idempotent", testKeyedInvocationDeploymentScope},
		{"queue_batch_admission_fences_claim_and_recovers_environment", testQueueBatchClaimAdmission},
		{"legacy_claim_does_not_release_another_rows_slot", testLegacyClaimDoesNotReleaseReservedSlot},
		{"lease_requeue_releases_each_slot", testLeaseRequeueReleasesEachSlot},
		{"deadline_force_only_releases_transitions", testDeadlineForceOnlyReleasesTransitions},
		{"unified_dead_letter_ledger_replays_invocation", testUnifiedDeadLetterLedger},
		{"mirror_rule_rejects_oversized_redaction_list", testMirrorRuleRejectsOversizedRedactionList},
		{"mirror_rule_update_rejects_oversized_redaction_list", testMirrorRuleUpdateRejectsOversizedRedactionList},
		{"execution_intent_lifecycle_is_leased_and_bounded", testExecutionIntentLifecycle},
		{"app_task_lifecycle_pins_deployment_and_fences_replay", testAppTaskLifecycle},
		{"app_task_attach_session_is_atomic_and_lease_fenced", testAppTaskAttachSession},
		{"app_task_claim_respects_node_ownership", testAppTaskClaimRespectsNodeOwnership},
		{"workflow_admission_recovery_and_cancel_are_atomic", testWorkflowAdmissionRecoveryAndCancel},
		{"workflow_run_creation_is_idempotent_and_quota_safe", testWorkflowRunCreateIdempotency},
		{"workflow_concurrency_limit_queues_and_releases_runs", testWorkflowConcurrencyLimitQueues},
		{"workflow_waits_and_attempts_are_durable", testWorkflowWaitsAndAttempts},
		{"workflow_control_steps_are_consistent", testWorkflowControlSteps},
		{"public_status_lifecycle_is_idempotent", testPublicStatusLifecycle},
		{"account_deploy_rate_window_is_fixed_and_durable", testAccountDeployRateWindow},
		{"instance_runtime_publication_is_atomic", testPublishInstanceRuntime},
		{"owned_runtime_publication_is_fenced", testOwnedRuntimePublication},
		{"deployment_scaling_clocks_are_owned", testDeploymentScalingClocks},
		{"layer_deletion_claims_are_durable", testLayerDeletionClaims},
		{"production_queue_reader_rejects_other_sources", testProductionQueueReader},
		{"startup_cpu_boost_reservation_is_durable_and_expires", testStartupCPUBoostReservation},
		{"parked_instance_retention_is_lifecycle_gated", testParkedInstanceRetention},
		{"retained_layers_and_deletion_artifacts_match", testRetainedLayersAndDeletionArtifacts},
		{"snapshot_delete_intent_is_durable", testSnapshotDeleteIntent},
		{"log_event_insert_is_idempotent_and_queries_are_tenant_scoped", testLogEventInsertAndList},
		{"log_event_search_filters_and_facets", testLogEventSearchAndFacets},
		{"log_event_projection_sources", testLogProjectionSources},
		{"log_saved_searches", testLogSavedSearches},
		{"log_search_alert_rule_round_trips", testLogSearchAlertRuleRoundTrips},
		{"dashboards_are_account_scoped", testDashboards},
		{"alert_episodes_follow_rule_state", testAlertEpisodesFollowRuleState},
		{"route_monitor_incident_summaries_are_account_scoped", testRouteMonitorIncidentSummariesAreAccountScoped},
		{"incident_notes_follow_their_incident", testIncidentNotesFollowTheirIncident},
		{"app_deletion_claim_closes_restore_window", testAppDeletionClaim},
		{"preview_lifecycle_is_scoped_and_reclaimable", testPreviewLifecycle},
		{"scenario_test_namespace_is_scoped_and_reaped", testScenarioTestNamespace},
		{"scenario_containment_and_capture_survive_namespace_cleanup", testScenarioRetainedContainment},
		{"scenario_action_policy_readers_retain_isolation_after_cleanup", testScenarioActionPolicyReaders},
		{"mcp_compatibility_snapshots_and_recovery_leases_are_fenced", testMCPCompatibilityAndRecovery},
		{"preview_teardown_claim_fences_reopen", testPreviewTeardownClaim},
		{"pr_preview_lease_reopens_and_renews", testPRPreviewLease},
		{"terminal_job_task_retains_logs", testJobTaskTerminalLogs},
		{"job_task_log_target_is_scoped_and_tracks_the_instance", testJobTaskLogTarget},
		{"job_run_attach_session_is_atomic_scoped_and_never_replayed", testJobRunAttach},
		{"job_run_process_overrides_are_snapshotted_and_replayed", testJobRunProcess},
		{"job_without_a_command_is_created", testJobWithoutCommand},
		{"image_run_runner_jobs_are_cached_hidden_and_evicted", testImageRunJobs},
		{"exclusive_operation_work_history_is_account_scoped", testExclusiveOperationWorkHistory},
		{"job_boot_failures_obey_retry_budget_and_fence_late_exits", testJobBootFailureBudget},
		{"stale_job_task_reap_is_fenced_and_obeys_retry_budget", testJobTaskReapClaimed},
		{"queued_job_capacity_deferral_preserves_retry", testJobTaskDeferQueued},
		{"service_capacity/intent", testServiceCapacityIntent},
		{"service_capacity/enable", testServiceCapacityEnable},
		{"service_capacity/concurrent", testServiceCapacityConcurrent},
		{"service_capacity/recovery", testServiceCapacityRecovery},
		{"service_capacity/heterogeneous", testServiceCapacityHeterogeneous},
		{"service_capacity/sidecar_cpu", testServiceCapacitySidecarCPU},
		{"service_capacity/admitted_shape", testServiceCapacityAdmittedShape},
		{"service_capacity/warm_promotion_shape", testServiceCapacityWarmPromotionShape},
		{"service_capacity/warm_promotion_slots", testServiceCapacityWarmPromotionSlots},
		{"service_capacity/warm_recovery", testServiceCapacityWarmRecovery},
		{"service_capacity/warm_demotion", testServiceCapacityWarmDemotion},
		{"job_attempt_replay_and_flexible_expiry_are_durable", testJobAttemptReplayAndFlexibleExpiry},
		{"scheduled_command_cron_cursor_and_run_history_are_consistent", testScheduledCommandCronLifecycle},
		{"node_admission_ceiling_is_enforced_at_insert", testNodeAdmissionCeiling},
		{"node_admission_ceiling_is_enforced_on_migration", testNodeAdmissionCeilingOnMigration},
		{"runtime_config_change_orders_with_instance_start", testRuntimeConfigChangeOrdersWithInstanceStart},
		{"snapshot_publication_fences_runtime_config_changes", testSnapshotPublicationFencesRuntimeConfigChanges},
		{"scoped_runtime_changes_preserve_neighbor_snapshots", testScopedRuntimeChangesPreserveNeighborSnapshots},
		{"project_config_reaches_runtime_values", testProjectConfigReachesRuntimeValues},
		{"project_config_change_invalidates_member_snapshots", testProjectConfigChangeInvalidatesMemberSnapshots},
		{"project_secrets_reach_runtime_values", testProjectSecretsReachRuntimeValues},
		{"project_secret_change_invalidates_member_snapshots", testProjectSecretChangeInvalidatesMemberSnapshots},
		{"runtime_input_receipts_are_immutable_and_preserved_in_snapshots", testRuntimeInputReceipts},
		{"runtime_input_receipts_check_secret_versions", testRuntimeInputReceiptSecretVersions},
		{"runtime_input_receipts_preserve_sidecar_secret_access", testRuntimeInputReceiptSidecarSecretAccess},
		{"runtime_input_receipt_publication_is_atomic", testRuntimeInputReceiptPublication},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.fn(t, Seed(t, open(t)))
		})
	}
}

func testScheduledCommandCronLifecycle(t *testing.T, fx *Fixture) {
	if err := fx.Store.SetDeploymentRootfs(fx.Ctx, fx.Deployment.ID, "/local/cron.ext4", "apps/conformance/cron-rootfs.ext4", 4096); err != nil {
		t.Fatalf("SetDeploymentRootfs: %v", err)
	}
	cron, err := fx.Store.CreateCronWithOptions(fx.Ctx, fx.App.ID, "* * * * *", "", true, state.CronOptions{
		Command: []string{"bin/maintenance", "--compact"},
	})
	if err != nil {
		t.Fatalf("CreateCronWithOptions: %v", err)
	}

	firedAt := time.Now().UTC().Truncate(time.Minute)
	first, created, err := fx.Store.CreateScheduledCronAppTask(fx.Ctx, cron.ID, nil, firedAt)
	if err != nil || !created {
		t.Fatalf("first scheduled fire = %+v, created=%t, err=%v", first, created, err)
	}
	if first.Kind != state.AppTaskKindCron || first.CronID != cron.ID || first.DeploymentID != fx.Deployment.ID ||
		first.ScheduledFor == nil || !first.ScheduledFor.Equal(firedAt) || len(first.Command) != 2 || first.Command[0] != "bin/maintenance" {
		t.Fatalf("first scheduled task did not preserve cron metadata: %+v", first)
	}

	secondAt := firedAt.Add(time.Minute)
	second, created, err := fx.Store.CreateScheduledCronAppTask(fx.Ctx, cron.ID, &firedAt, secondAt)
	if err != nil || !created {
		t.Fatalf("second scheduled fire = %+v, created=%t, err=%v", second, created, err)
	}
	duplicate, created, err := fx.Store.CreateScheduledCronAppTask(fx.Ctx, cron.ID, &firedAt, secondAt)
	if err != nil || created || duplicate.ID != "" {
		t.Fatalf("stale scheduled fire = %+v, created=%t, err=%v; want no-op", duplicate, created, err)
	}
	if active, err := fx.Store.CountActiveCronAppTasks(fx.Ctx, cron.ID); err != nil || active != 2 {
		t.Fatalf("CountActiveCronAppTasks = %d, %v; want 2", active, err)
	}
	runs, err := fx.Store.ListCronAppTaskRuns(fx.Ctx, cron.ID, 10, "")
	if err != nil || len(runs) != 2 || runs[0].ID != second.ID || runs[1].ID != first.ID {
		t.Fatalf("ListCronAppTaskRuns = %+v, %v; want newest-first history", runs, err)
	}
}

func testManualCommandCronFireNow(t *testing.T, fx *Fixture) {
	if err := fx.Store.SetDeploymentRootfs(fx.Ctx, fx.Deployment.ID, "/local/manual-cron.ext4", "apps/conformance/manual-cron-rootfs.ext4", 4096); err != nil {
		t.Fatalf("SetDeploymentRootfs: %v", err)
	}
	cron, err := fx.Store.CreateCronWithOptions(fx.Ctx, fx.App.ID, "0 0 1 1 *", "", true, state.CronOptions{
		Command: []string{"bin/maintenance", "--compact"}, RetryMax: 2, RetryBackoffSeconds: 30,
	})
	if err != nil {
		t.Fatalf("CreateCronWithOptions: %v", err)
	}
	cursor := time.Date(2026, 9, 24, 8, 0, 0, 0, time.UTC)
	if err := fx.Store.MarkCronFired(fx.Ctx, cron.ID, cursor); err != nil {
		t.Fatalf("MarkCronFired: %v", err)
	}
	requestID, err := fx.Store.InsertFireNowRequest(fx.Ctx, cron.ID, fx.Account.ID)
	if err != nil {
		t.Fatalf("InsertFireNowRequest: %v", err)
	}
	claimed, err := fx.Store.ClaimPendingFireNowRequest(fx.Ctx)
	if err != nil || claimed.ID != requestID || claimed.Status != state.FireNowStatusRunning {
		t.Fatalf("ClaimPendingFireNowRequest = %+v, %v; want running request %s", claimed, err, requestID)
	}

	firedAt := time.Now().UTC()
	task, err := fx.Store.CreateManualCronAppTaskForFireNow(fx.Ctx, requestID, firedAt)
	if err != nil {
		t.Fatalf("CreateManualCronAppTaskForFireNow: %v", err)
	}
	if task.CronID != cron.ID || task.Kind != state.AppTaskKindCron || task.DeploymentID != fx.Deployment.ID ||
		task.ScheduledFor != nil || task.RetryMax != 2 || task.RetryBackoffSeconds != 30 ||
		len(task.Command) != 2 || task.Command[0] != "bin/maintenance" {
		t.Fatalf("manual command task = %+v; want cron settings and no scheduled_for", task)
	}
	request, err := fx.Store.GetFireNowRequest(fx.Ctx, requestID)
	if err != nil || request.Status != state.FireNowStatusSucceeded || request.TaskID == nil || *request.TaskID != task.ID || request.InvocationID != nil {
		t.Fatalf("fire-now request = %+v, %v; want successful task receipt", request, err)
	}
	replayed, err := fx.Store.CreateManualCronAppTaskForFireNow(fx.Ctx, requestID, firedAt.Add(time.Second))
	if err != nil || replayed.ID != task.ID {
		t.Fatalf("idempotent replay task = %+v, %v; want original %s", replayed, err, task.ID)
	}
	storedCron, err := fx.Store.CronByID(fx.Ctx, cron.ID)
	if err != nil || !storedCron.LastFiredAt.Equal(cursor) {
		t.Fatalf("cron cursor = %v, %v; want unchanged %v", storedCron.LastFiredAt, err, cursor)
	}
	runs, err := fx.Store.ListCronAppTaskRuns(fx.Ctx, cron.ID, 10, "")
	if err != nil || len(runs) != 1 || runs[0].ID != task.ID {
		t.Fatalf("command cron runs = %+v, %v; want exactly one task", runs, err)
	}
}

func testAppTaskLifecycle(t *testing.T, fx *Fixture) {
	base := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	if _, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindManual, Command: []string{"bin/check"}, CreatedAt: base,
	}); !errors.Is(err, state.ErrAppTaskDeploymentUnavailable) {
		t.Fatalf("CreateAppTask without rootfs = %v, want ErrAppTaskDeploymentUnavailable", err)
	}
	if err := fx.Store.SetDeploymentRootfs(fx.Ctx, fx.Deployment.ID, "/local/app.ext4", "apps/conformance/rootfs.ext4", 4096); err != nil {
		t.Fatalf("SetDeploymentRootfs: %v", err)
	}

	command := []string{"bin/migrate", "--safe"}
	created, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindManual, Command: command, CreatedAt: base,
	})
	if err != nil {
		t.Fatalf("CreateAppTask: %v", err)
	}
	command[0] = "mutated"
	if created.Status != state.AppTaskQueued || created.DeploymentScope != api.DefaultEnvScope ||
		created.ArtifactKey != "apps/conformance/rootfs.ext4" || created.ImageDigest != fx.Deployment.ImageDigest ||
		created.TimeoutSeconds != state.AppTaskDefaultTimeoutSeconds ||
		created.MaxOutputBytes != state.AppTaskDefaultMaxOutputBytes {
		t.Fatalf("created app task = %+v", created)
	}
	stored, err := fx.Store.AppTaskByID(fx.Ctx, fx.Account.ID, fx.App.ID, created.ID)
	if err != nil || len(stored.Command) != 2 || stored.Command[0] != "bin/migrate" {
		t.Fatalf("AppTaskByID = %+v, err=%v", stored, err)
	}
	if _, err := fx.Store.AppTaskByID(fx.Ctx, uuid.NewString(), fx.App.ID, created.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account AppTaskByID = %v, want ErrNotFound", err)
	}
	listed, err := fx.Store.ListAppTasks(fx.Ctx, fx.Account.ID, fx.App.ID, 10, 0)
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("ListAppTasks = %+v, err=%v", listed, err)
	}

	claimedAt := base.Add(time.Second)
	claimed, err := fx.Store.ClaimNextAppTask(fx.Ctx, "schedd-a", claimedAt, time.Minute)
	if err != nil {
		t.Fatalf("ClaimNextAppTask: %v", err)
	}
	if claimed.ID != created.ID || claimed.Status != state.AppTaskRestoring || claimed.LeaseToken == nil || claimed.LeaseOwner == nil || *claimed.LeaseOwner != "schedd-a" {
		t.Fatalf("claimed app task = %+v", claimed)
	}
	if _, err := fx.Store.ClaimNextAppTask(fx.Ctx, "schedd-b", claimedAt, time.Minute); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second ClaimNextAppTask = %v, want ErrNotFound", err)
	}
	if err := fx.Store.RenewAppTaskLease(fx.Ctx, created.ID, *claimed.LeaseToken, claimedAt.Add(500*time.Millisecond), time.Minute); err != nil {
		t.Fatalf("RenewAppTaskLease: %v", err)
	}
	if err := fx.Store.RenewAppTaskLease(fx.Ctx, created.ID, uuid.NewString(), claimedAt.Add(750*time.Millisecond), time.Minute); !errors.Is(err, state.ErrAppTaskLeaseLost) {
		t.Fatalf("RenewAppTaskLease(stale token) = %v, want ErrAppTaskLeaseLost", err)
	}
	cancelledIntent, err := fx.Store.RequestAppTaskCancellation(fx.Ctx, fx.Account.ID, fx.App.ID, created.ID, claimedAt.Add(time.Second))
	if err != nil || cancelledIntent.Status != state.AppTaskRestoring || cancelledIntent.CancelRequested == nil {
		t.Fatalf("RequestAppTaskCancellation(restoring) = %+v, err=%v", cancelledIntent, err)
	}
	if err := fx.Store.RenewAppTaskLease(fx.Ctx, created.ID, *claimed.LeaseToken, claimedAt.Add(1500*time.Millisecond), time.Minute); !errors.Is(err, state.ErrAppTaskLeaseLost) {
		t.Fatalf("RenewAppTaskLease(cancelled) = %v, want ErrAppTaskLeaseLost", err)
	}
	if _, err := fx.Store.MarkAppTaskRunning(fx.Ctx, created.ID, *claimed.LeaseToken, claimedAt.Add(1500*time.Millisecond)); !errors.Is(err, state.ErrAppTaskLeaseLost) {
		t.Fatalf("MarkAppTaskRunning(cancelled) = %v, want ErrAppTaskLeaseLost", err)
	}
	terminal, err := fx.Store.CompleteAppTask(fx.Ctx, state.CompleteAppTaskParams{
		ID: created.ID, LeaseToken: *claimed.LeaseToken, Status: state.AppTaskCancelled,
		FinishedAt: claimedAt.Add(2 * time.Second),
	})
	if err != nil || terminal.Status != state.AppTaskCancelled || terminal.FinishedAt == nil || terminal.LeaseToken != nil {
		t.Fatalf("CompleteAppTask(cancelled) = %+v, err=%v", terminal, err)
	}
	idempotent, err := fx.Store.RequestAppTaskCancellation(fx.Ctx, fx.Account.ID, fx.App.ID, created.ID, claimedAt.Add(3*time.Second))
	if err != nil || idempotent.Status != state.AppTaskCancelled || !idempotent.UpdatedAt.Equal(terminal.UpdatedAt) {
		t.Fatalf("terminal cancellation changed row: before=%+v after=%+v err=%v", terminal, idempotent, err)
	}

	successIntent, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindManual, Command: []string{"bin/reindex"}, CreatedAt: base.Add(4 * time.Second),
	})
	if err != nil {
		t.Fatalf("CreateAppTask(success): %v", err)
	}
	successClaim, err := fx.Store.ClaimNextAppTask(fx.Ctx, "schedd-a", base.Add(5*time.Second), time.Minute)
	if err != nil || successClaim.ID != successIntent.ID {
		t.Fatalf("ClaimNextAppTask(success) = %+v, err=%v", successClaim, err)
	}
	running, err := fx.Store.MarkAppTaskRunning(fx.Ctx, successIntent.ID, *successClaim.LeaseToken, base.Add(6*time.Second))
	if err != nil || running.Status != state.AppTaskRunning || running.StartedAt == nil {
		t.Fatalf("MarkAppTaskRunning = %+v, err=%v", running, err)
	}
	exitZero := 0
	succeeded, err := fx.Store.CompleteAppTask(fx.Ctx, state.CompleteAppTaskParams{
		ID: successIntent.ID, LeaseToken: *successClaim.LeaseToken, Status: state.AppTaskSucceeded,
		StdoutTail: "migrated\n", ExitCode: &exitZero, FinishedAt: base.Add(7 * time.Second),
	})
	if err != nil || succeeded.Status != state.AppTaskSucceeded || succeeded.StdoutTail != "migrated\n" {
		t.Fatalf("CompleteAppTask(succeeded) = %+v, err=%v", succeeded, err)
	}
	if _, err := fx.Store.CompleteAppTask(fx.Ctx, state.CompleteAppTaskParams{
		ID: successIntent.ID, LeaseToken: *successClaim.LeaseToken, Status: state.AppTaskSucceeded,
		ExitCode: &exitZero, FinishedAt: base.Add(8 * time.Second),
	}); !errors.Is(err, state.ErrAppTaskLeaseLost) {
		t.Fatalf("replayed CompleteAppTask = %v, want ErrAppTaskLeaseLost", err)
	}

	raceIntent, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindManual, Command: []string{"bin/race"}, CreatedAt: base.Add(8 * time.Second),
	})
	if err != nil {
		t.Fatalf("CreateAppTask(cancellation race): %v", err)
	}
	raceClaim, err := fx.Store.ClaimNextAppTask(fx.Ctx, "schedd-a", base.Add(8*time.Second+100*time.Millisecond), time.Minute)
	if err != nil || raceClaim.ID != raceIntent.ID {
		t.Fatalf("ClaimNextAppTask(cancellation race) = %+v, err=%v", raceClaim, err)
	}
	if _, err := fx.Store.MarkAppTaskRunning(fx.Ctx, raceIntent.ID, *raceClaim.LeaseToken, base.Add(8*time.Second+200*time.Millisecond)); err != nil {
		t.Fatalf("MarkAppTaskRunning(cancellation race): %v", err)
	}
	if _, err := fx.Store.RequestAppTaskCancellation(fx.Ctx, fx.Account.ID, fx.App.ID, raceIntent.ID, base.Add(8*time.Second+300*time.Millisecond)); err != nil {
		t.Fatalf("RequestAppTaskCancellation(running): %v", err)
	}
	if _, err := fx.Store.CompleteAppTask(fx.Ctx, state.CompleteAppTaskParams{
		ID: raceIntent.ID, LeaseToken: *raceClaim.LeaseToken, Status: state.AppTaskSucceeded,
		ExitCode: &exitZero, FinishedAt: base.Add(8*time.Second + 400*time.Millisecond),
	}); !errors.Is(err, state.ErrAppTaskCancellationPending) {
		t.Fatalf("CompleteAppTask(success after cancellation) = %v, want ErrAppTaskCancellationPending", err)
	}
	if _, err := fx.Store.CompleteAppTask(fx.Ctx, state.CompleteAppTaskParams{
		ID: raceIntent.ID, LeaseToken: *raceClaim.LeaseToken, Status: state.AppTaskCancelled,
		FinishedAt: base.Add(8*time.Second + 500*time.Millisecond),
	}); err != nil {
		t.Fatalf("CompleteAppTask(cancellation race): %v", err)
	}

	restoreIntent, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindManual, Command: []string{"bin/repair"}, CreatedAt: base.Add(9 * time.Second),
	})
	if err != nil {
		t.Fatalf("CreateAppTask(restore): %v", err)
	}
	if _, err := fx.Store.ClaimNextAppTask(fx.Ctx, "schedd-a", base.Add(10*time.Second), time.Second); err != nil {
		t.Fatalf("ClaimNextAppTask(restore): %v", err)
	}
	sweep, err := fx.Store.SweepExpiredAppTasks(fx.Ctx, base.Add(12*time.Second))
	if err != nil || sweep.RequeuedRestores != 1 || sweep.FailedRuns != 0 || sweep.Cancelled != 0 {
		t.Fatalf("SweepExpiredAppTasks(restore) = %+v, err=%v", sweep, err)
	}
	reclaimed, err := fx.Store.ClaimNextAppTask(fx.Ctx, "schedd-b", base.Add(13*time.Second), time.Second)
	if err != nil || reclaimed.ID != restoreIntent.ID {
		t.Fatalf("reclaim restored task = %+v, err=%v", reclaimed, err)
	}
	if _, err := fx.Store.MarkAppTaskRunning(fx.Ctx, reclaimed.ID, *reclaimed.LeaseToken, base.Add(13*time.Second).Add(500*time.Millisecond)); err != nil {
		t.Fatalf("MarkAppTaskRunning(reclaimed): %v", err)
	}
	sweep, err = fx.Store.SweepExpiredAppTasks(fx.Ctx, base.Add(15*time.Second))
	if err != nil || sweep.FailedRuns != 1 || sweep.RequeuedRestores != 0 {
		t.Fatalf("SweepExpiredAppTasks(running) = %+v, err=%v", sweep, err)
	}
	failed, err := fx.Store.AppTaskByID(fx.Ctx, fx.Account.ID, fx.App.ID, restoreIntent.ID)
	if err != nil || failed.Status != state.AppTaskFailed || failed.FailureCode == nil || *failed.FailureCode != "lease_expired" {
		t.Fatalf("expired running task = %+v, err=%v", failed, err)
	}

	release, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindRelease, Command: []string{"bin/release"}, CommandShell: true,
		CreatedAt: base.Add(16 * time.Second),
	})
	if err != nil || release.Kind != state.AppTaskKindRelease || !release.CommandShell {
		t.Fatalf("CreateAppTask(release) = %+v, err=%v", release, err)
	}
	byDeployment, err := fx.Store.ReleaseAppTaskByDeployment(fx.Ctx, fx.Deployment.ID)
	if err != nil || byDeployment.ID != release.ID {
		t.Fatalf("ReleaseAppTaskByDeployment = %+v, err=%v", byDeployment, err)
	}
	if _, err := fx.Store.CreateAppTask(fx.Ctx, state.CreateAppTaskParams{
		AccountID: fx.Account.ID, AppID: fx.App.ID, DeploymentID: fx.Deployment.ID,
		Kind: state.AppTaskKindRelease, Command: []string{"bin/release-again"}, CreatedAt: base.Add(17 * time.Second),
	}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate release task = %v, want ErrConflict", err)
	}
	if _, err := fx.Store.SoftDeleteAppCascade(fx.Ctx, fx.App.ID); err != nil {
		t.Fatalf("SoftDeleteAppCascade: %v", err)
	}
	release, err = fx.Store.AppTaskByID(fx.Ctx, fx.Account.ID, fx.App.ID, release.ID)
	if err != nil || release.Status != state.AppTaskCancelled || release.FinishedAt == nil {
		t.Fatalf("release task after app deletion = %+v, err=%v", release, err)
	}
}

func testQueueBindingState(t *testing.T, fx *Fixture) {
	now := time.Now().UTC()
	for _, inv := range []state.Invocation{
		{AppID: fx.App.ID, AccountID: fx.Account.ID, Source: state.InvocationQueue, QueueName: "orders", State: state.InvocationPending, Headers: []byte(`{"X-Gregale-Trace-Id":"4bf92f3577b34da6a3ce929d0e0e4736"}`), DueAt: now, CreatedAt: now.Add(-time.Minute)},
		{AppID: fx.App.ID, AccountID: fx.Account.ID, Source: state.InvocationQueue, QueueName: "payments", State: state.InvocationPending, DueAt: now, CreatedAt: now.Add(-2 * time.Minute)},
		{AppID: fx.App.ID, AccountID: fx.Account.ID, Source: state.InvocationQueue, QueueName: "orders", State: state.InvocationDeadLetter, DueAt: now, CreatedAt: now.Add(-30 * time.Second)},
	} {
		if _, err := fx.Store.EnqueueInvocation(fx.Ctx, inv); err != nil {
			t.Fatalf("EnqueueInvocation(%s): %v", inv.QueueName, err)
		}
	}
	stats, err := fx.Store.QueueStateForQueue(fx.Ctx, fx.App.ID, "orders")
	if err != nil {
		t.Fatalf("QueueStateForQueue: %v", err)
	}
	if stats.Depth != 1 || stats.DeadLetter != 1 || stats.OldestPendingAt.IsZero() {
		t.Fatalf("orders queue stats = %+v, want depth=1 dead_letter=1 oldest pending", stats)
	}
	payments, err := fx.Store.QueueStateForQueue(fx.Ctx, fx.App.ID, "payments")
	if err != nil {
		t.Fatalf("QueueStateForQueue(payments): %v", err)
	}
	if payments.Depth != 1 || payments.DeadLetter != 0 {
		t.Fatalf("payments queue stats = %+v, want depth=1 dead_letter=0", payments)
	}
	traceRows, err := fx.Store.ListInvocationsByTraceID(fx.Ctx, fx.Account.ID, "4bf92f3577b34da6a3ce929d0e0e4736", 10)
	if err != nil {
		t.Fatalf("ListInvocationsByTraceID: %v", err)
	}
	if len(traceRows) != 1 || traceRows[0].QueueName != "orders" {
		t.Fatalf("trace queue rows = %+v, want one orders row", traceRows)
	}
}

func testUnifiedDeadLetterLedger(t *testing.T, fx *Fixture) {
	now := time.Now().UTC()
	inv, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID, Source: state.InvocationQueue,
		State: state.InvocationPending, Method: "POST", Path: "/",
		Payload: []byte(`{"order_id":"dlq-1"}`), Headers: []byte(`{"x-test":"1"}`),
		DueAt: now, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation: %v", err)
	}
	if _, err := fx.Store.ClaimInvocation(fx.Ctx, inv.ID, "dlq-test-instance", 30); err != nil {
		t.Fatalf("ClaimInvocation: %v", err)
	}
	if err := fx.Store.FailInvocation(fx.Ctx, inv.ID, "runner unavailable", time.Second, 1); err != nil {
		t.Fatalf("FailInvocation: %v", err)
	}

	events, err := fx.Store.ListDeadLetterEvents(fx.Ctx, fx.App.ID, 10, "")
	if err != nil {
		t.Fatalf("ListDeadLetterEvents: %v", err)
	}
	if len(events) != 1 || events[0].Source != "invocation" || events[0].SourceID != inv.ID {
		t.Fatalf("dead-letter events = %+v, want one invocation event", events)
	}
	accountEvents, err := fx.Store.ListDeadLetterEventsForAccount(fx.Ctx, fx.Account.ID, 10, "")
	if err != nil || len(accountEvents) != 1 || accountEvents[0].ID != events[0].ID {
		t.Fatalf("account dead-letter events = %+v, %v", accountEvents, err)
	}
	if _, err := fx.Store.DeadLetterEventByAccountID(fx.Ctx, fx.Account.ID, events[0].ID); err != nil {
		t.Fatalf("DeadLetterEventByAccountID: %v", err)
	}
	event, err := fx.Store.DeadLetterEventByID(fx.Ctx, fx.App.ID, events[0].ID)
	if err != nil {
		t.Fatalf("DeadLetterEventByID: %v", err)
	}
	if string(event.Payload) != string(inv.Payload) || string(event.Headers) != string(inv.Headers) {
		t.Fatalf("event payload/headers = %s/%s, want %s/%s", event.Payload, event.Headers, inv.Payload, inv.Headers)
	}
	replayed, err := fx.Store.ReplayDeadLetterEvent(fx.Ctx, fx.Account.ID, fx.App.ID, event.ID)
	if err != nil {
		t.Fatalf("ReplayDeadLetterEvent: %v", err)
	}
	if replayed.ReplayedAt == nil {
		t.Fatal("replayed event has nil replayed_at")
	}
	got, err := fx.Store.InvocationByID(fx.Ctx, inv.ID)
	if err != nil {
		t.Fatalf("InvocationByID after replay: %v", err)
	}
	if got.State != state.InvocationPending || got.Attempts != 0 {
		t.Fatalf("invocation after replay = %+v, want pending with zero attempts", got)
	}
	if _, err := fx.Store.ReplayDeadLetterEventForAccount(fx.Ctx, fx.Account.ID, event.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("ReplayDeadLetterEventForAccount after app replay: err = %v, want ErrNotFound", err)
	}
	if n, err := fx.Store.ReplayDeadLetterEventsForAccount(fx.Ctx, fx.Account.ID, 10); err != nil || n != 0 {
		t.Fatalf("ReplayDeadLetterEventsForAccount = %d, %v; want 0", n, err)
	}
	if err := fx.Store.DeleteDeadLetterEventForAccount(fx.Ctx, fx.Account.ID, event.ID); err != nil {
		t.Fatalf("DeleteDeadLetterEventForAccount: %v", err)
	}
	if n, err := fx.Store.DeleteDeadLetterEventsForAccount(fx.Ctx, fx.Account.ID, 10); err != nil || n != 0 {
		t.Fatalf("DeleteDeadLetterEventsForAccount = %d, %v; want 0", n, err)
	}

	// Automatic Failed Events retention removes only the projection. Create a
	// second terminal source so the explicit discard assertions above and the
	// bounded cleanup contract both exercise the two independent paths.
	retained, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID, Source: state.InvocationQueue,
		State: state.InvocationPending, Method: "POST", Path: "/",
		Payload: []byte(`{"order_id":"dlq-retention"}`), DueAt: now, CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation retention fixture: %v", err)
	}
	if _, err := fx.Store.ClaimInvocation(fx.Ctx, retained.ID, "dlq-retention-instance", 30); err != nil {
		t.Fatalf("ClaimInvocation retention fixture: %v", err)
	}
	if err := fx.Store.FailInvocation(fx.Ctx, retained.ID, "retention fixture", time.Second, 1); err != nil {
		t.Fatalf("FailInvocation retention fixture: %v", err)
	}
	retentionEvents, err := fx.Store.ListDeadLetterEvents(fx.Ctx, fx.App.ID, 10, "")
	if err != nil || len(retentionEvents) != 1 || retentionEvents[0].SourceID != retained.ID {
		t.Fatalf("retention events = %+v, %v; want one retained source", retentionEvents, err)
	}
	if n, err := fx.Store.PurgeExpiredDeadLetterEvents(fx.Ctx, now.Add(24*time.Hour), 10); err != nil || n != 1 {
		t.Fatalf("PurgeExpiredDeadLetterEvents = %d, %v; want one projection", n, err)
	}
	if _, err := fx.Store.DeadLetterEventByID(fx.Ctx, fx.App.ID, retentionEvents[0].ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("purged retention projection lookup = %v, want ErrNotFound", err)
	}
}

func testProjectBindingUpdate(t *testing.T, fx *Fixture) {
	project, err := fx.Store.CreateProject(fx.Ctx, state.Project{
		AccountID: fx.Account.ID, Slug: "binding-" + uuid.NewString()[:8],
		ProductionBranch: "main", ScanSource: state.ProjectScanSourceConvention,
	})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := fx.Store.UpdateProjectBinding(fx.Ctx, fx.Account.ID, project.ID, "", "release", 0)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ProductionBranch != "release" || updated.RepoFullName != "" || updated.InstallID != 0 {
		t.Fatalf("updated project = %+v", updated)
	}
	if _, err := fx.Store.UpdateProjectBinding(fx.Ctx, uuid.NewString(), project.ID, "", "other", 0); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account update err = %v, want ErrNotFound", err)
	}
}

func testProjectEnvironmentRegistry(t *testing.T, fx *Fixture) {
	project, err := fx.Store.CreateProject(fx.Ctx, state.Project{
		AccountID: fx.Account.ID, Slug: "environment-" + uuid.NewString()[:8],
		ProductionBranch: "main", ScanSource: state.ProjectScanSourceConvention,
	})
	if err != nil {
		t.Fatal(err)
	}

	environments, err := fx.Store.ListProjectEnvironments(fx.Ctx, fx.Account.ID, project.ID)
	if err != nil {
		t.Fatalf("ListProjectEnvironments(initial): %v", err)
	}
	if len(environments) != 1 || environments[0].Slug != "production" || !environments[0].Protected {
		t.Fatalf("initial environments = %+v, want protected production", environments)
	}

	staging, err := fx.Store.CreateProjectEnvironment(fx.Ctx, state.ProjectEnvironment{
		AccountID: fx.Account.ID, ProjectID: project.ID, Slug: "staging",
	})
	if err != nil {
		t.Fatalf("CreateProjectEnvironment: %v", err)
	}
	if staging.Protected {
		t.Fatalf("new staging environment = %+v, want unprotected", staging)
	}
	if _, err := fx.Store.CreateProjectEnvironment(fx.Ctx, state.ProjectEnvironment{
		AccountID: fx.Account.ID, ProjectID: project.ID, Slug: "staging",
	}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("duplicate environment err = %v, want ErrConflict", err)
	}

	got, err := fx.Store.ProjectEnvironmentBySlug(fx.Ctx, fx.Account.ID, project.ID, "staging")
	if err != nil {
		t.Fatalf("ProjectEnvironmentBySlug: %v", err)
	}
	if got.ID != staging.ID || got.Slug != "staging" || got.Protected {
		t.Fatalf("staging environment = %+v", got)
	}

	updated, err := fx.Store.UpdateProjectEnvironmentProtection(fx.Ctx, fx.Account.ID, project.ID, "staging", true)
	if err != nil {
		t.Fatalf("UpdateProjectEnvironmentProtection: %v", err)
	}
	if !updated.Protected || updated.ID != staging.ID {
		t.Fatalf("updated staging environment = %+v, want protected and stable ID", updated)
	}
	values, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(`{"region":"eu","replicas":2}`))
	if err != nil {
		t.Fatal(err)
	}
	versionOne, err := fx.Store.CreateProjectEnvironmentConfigVersion(fx.Ctx, state.ProjectEnvironmentConfig{
		AccountID: fx.Account.ID, ProjectID: project.ID, EnvironmentSlug: staging.Slug,
		ConfigHash: hash, Values: values,
	})
	if err != nil {
		t.Fatalf("CreateProjectEnvironmentConfigVersion: %v", err)
	}
	if versionOne.Version != 1 || versionOne.ConfigHash != hash {
		t.Fatalf("first environment config version = %+v", versionOne)
	}
	values, hash, err = api.NormalizeProjectEnvironmentConfig([]byte(`{"region":"us"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.Store.CreateProjectEnvironmentConfigVersion(fx.Ctx, state.ProjectEnvironmentConfig{
		AccountID: fx.Account.ID, ProjectID: project.ID, EnvironmentSlug: staging.Slug,
		ConfigHash: hash, Values: values,
	}); err != nil {
		t.Fatalf("CreateProjectEnvironmentConfigVersion(second): %v", err)
	}
	latest, err := fx.Store.ProjectEnvironmentConfigLatest(fx.Ctx, fx.Account.ID, project.ID, staging.Slug)
	if err != nil {
		t.Fatalf("ProjectEnvironmentConfigLatest: %v", err)
	}
	if latest.Version != 2 || latest.ConfigHash != hash || string(latest.Values) != `{"region":"us"}` {
		t.Fatalf("latest environment config = %+v", latest)
	}
	if _, err := fx.Store.ProjectEnvironmentConfigLatest(fx.Ctx, uuid.NewString(), project.ID, staging.Slug); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account environment config err = %v, want ErrNotFound", err)
	}
	if _, err := fx.Store.ListProjectEnvironments(fx.Ctx, uuid.NewString(), project.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account environment list err = %v, want ErrNotFound", err)
	}
	if err := fx.Store.DeleteProjectEnvironment(fx.Ctx, fx.Account.ID, project.ID, staging.Slug); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("protected environment delete err = %v, want ErrConflict", err)
	}
	if _, err := fx.Store.UpdateProjectEnvironmentProtection(fx.Ctx, fx.Account.ID, project.ID, staging.Slug, false); err != nil {
		t.Fatalf("unprotect staging: %v", err)
	}
	projectApp, err := fx.Store.CreateApp(fx.Ctx, state.App{
		AccountID: fx.Account.ID, ProjectID: project.ID,
		Slug: "environment-api-" + uuid.NewString()[:8], WorkloadName: "api", Status: state.AppActive,
	})
	if err != nil {
		t.Fatalf("CreateProjectEnvironment app: %v", err)
	}
	live, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: projectApp.ID, Scope: staging.Slug, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:environment-api-live",
	})
	if err != nil {
		t.Fatalf("CreateDeployment(live staging): %v", err)
	}
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, live.ID, state.DeployLive, ""); err != nil {
		t.Fatalf("mark staging release live: %v", err)
	}
	if err := fx.Store.DeleteProjectEnvironment(fx.Ctx, fx.Account.ID, project.ID, staging.Slug); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("live environment delete err = %v, want ErrConflict", err)
	}
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, live.ID, state.DeploySuperseded, ""); err != nil {
		t.Fatalf("retire staging release: %v", err)
	}
	if err := fx.Store.DeleteProjectEnvironment(fx.Ctx, fx.Account.ID, project.ID, staging.Slug); err != nil {
		t.Fatalf("DeleteProjectEnvironment: %v", err)
	}
	if _, err := fx.Store.ProjectEnvironmentBySlug(fx.Ctx, fx.Account.ID, project.ID, staging.Slug); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("deleted environment lookup err = %v, want ErrNotFound", err)
	}
}

func testProjectEnvironmentRoutePolicy(t *testing.T, fx *Fixture) {
	project, err := fx.Store.CreateProject(fx.Ctx, state.Project{
		AccountID: fx.Account.ID, Slug: "routes-" + uuid.NewString()[:8],
		ProductionBranch: "main", ScanSource: state.ProjectScanSourceConvention,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.Store.CreateProjectEnvironment(fx.Ctx, state.ProjectEnvironment{
		AccountID: fx.Account.ID, ProjectID: project.ID, Slug: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	app, err := fx.Store.CreateApp(fx.Ctx, state.App{
		AccountID: fx.Account.ID, ProjectID: project.ID,
		Slug: "routes-api-" + uuid.NewString()[:8], WorkloadName: "api", Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.Store.GetProjectEnvironmentRoutePolicy(fx.Ctx, fx.Account.ID, app.ID, "staging"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("missing route policy err = %v, want ErrNotFound", err)
	}
	policy := state.ProjectEnvironmentRoutePolicy{
		AccountID: fx.Account.ID, ProjectID: project.ID, AppID: app.ID,
		EnvironmentSlug: "staging", OnlyAllowDeclaredRoutes: true,
		DeclaredRoutes: []state.DeclaredRoute{{Path: "/health", Methods: []string{"GET"}}},
	}
	if _, err := fx.Store.PutProjectEnvironmentRoutePolicy(fx.Ctx, state.ProjectEnvironmentRoutePolicy{
		AccountID: fx.Account.ID, ProjectID: project.ID, AppID: app.ID,
		EnvironmentSlug: "staging", OnlyAllowDeclaredRoutes: true,
	}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("empty enforced route policy err = %v, want ErrInvalidArgument", err)
	}
	created, err := fx.Store.PutProjectEnvironmentRoutePolicy(fx.Ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	if !created.OnlyAllowDeclaredRoutes || !reflect.DeepEqual(created.DeclaredRoutes, policy.DeclaredRoutes) || created.CreatedAt.IsZero() {
		t.Fatalf("created route policy = %+v", created)
	}
	got, err := fx.Store.GetProjectEnvironmentRoutePolicy(fx.Ctx, fx.Account.ID, app.ID, "staging")
	if err != nil {
		t.Fatal(err)
	}
	if !got.OnlyAllowDeclaredRoutes || !reflect.DeepEqual(got.DeclaredRoutes, policy.DeclaredRoutes) {
		t.Fatalf("stored route policy = %+v", got)
	}
	if _, err := fx.Store.GetProjectEnvironmentRoutePolicy(fx.Ctx, uuid.NewString(), app.ID, "staging"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account route policy err = %v, want ErrNotFound", err)
	}
	policy.OnlyAllowDeclaredRoutes = false
	policy.DeclaredRoutes = []state.DeclaredRoute{{Path: "/ready", Methods: []string{"HEAD"}}}
	updated, err := fx.Store.PutProjectEnvironmentRoutePolicy(fx.Ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	if updated.OnlyAllowDeclaredRoutes || !reflect.DeepEqual(updated.DeclaredRoutes, policy.DeclaredRoutes) || !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("updated route policy = %+v", updated)
	}
	if _, err := fx.Store.PutProjectEnvironmentRoutePolicy(fx.Ctx, state.ProjectEnvironmentRoutePolicy{
		AccountID: uuid.NewString(), ProjectID: project.ID, AppID: app.ID,
		EnvironmentSlug: "staging", DeclaredRoutes: policy.DeclaredRoutes,
	}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account route policy update err = %v, want ErrNotFound", err)
	}
}

func testProjectEnvironmentEdgePolicy(t *testing.T, fx *Fixture) {
	project, err := fx.Store.CreateProject(fx.Ctx, state.Project{
		AccountID: fx.Account.ID, Slug: "edge-" + uuid.NewString()[:8],
		ScanSource: state.ProjectScanSourceConvention,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.Store.CreateProjectEnvironment(fx.Ctx, state.ProjectEnvironment{
		AccountID: fx.Account.ID, ProjectID: project.ID, Slug: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	app, err := fx.Store.CreateApp(fx.Ctx, state.App{
		AccountID: fx.Account.ID, ProjectID: project.ID,
		Slug: "edge-api-" + uuid.NewString()[:8], WorkloadName: "api", Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.Store.GetProjectEnvironmentEdgePolicy(fx.Ctx, fx.Account.ID, app.ID, "staging"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("missing edge policy err = %v, want ErrNotFound", err)
	}
	policy := state.ProjectEnvironmentEdgePolicy{
		AccountID: fx.Account.ID, ProjectID: project.ID, AppID: app.ID, EnvironmentSlug: "staging",
		Rules: []state.ProjectEnvironmentEdgeRule{{
			Kind: state.EdgeRuleKindHeaders, MatchPath: "/", Priority: 100, Enabled: true,
			Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindHeaders, Headers: &state.EdgeRuleHeadersAction{
				ResponseHeaders: []state.EdgeRuleHeaderOp{{Name: "X-Environment", Value: "staging", Action: "set"}},
			}},
		}},
	}
	created, err := fx.Store.PutProjectEnvironmentEdgePolicy(fx.Ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	if created.CreatedAt.IsZero() || !reflect.DeepEqual(created.Rules, policy.Rules) {
		t.Fatalf("created edge policy = %+v", created)
	}
	got, err := fx.Store.GetProjectEnvironmentEdgePolicy(fx.Ctx, fx.Account.ID, app.ID, "staging")
	if err != nil || !reflect.DeepEqual(got.Rules, policy.Rules) {
		t.Fatalf("stored edge policy = %+v, err = %v", got, err)
	}
	if _, err := fx.Store.GetProjectEnvironmentEdgePolicy(fx.Ctx, uuid.NewString(), app.ID, "staging"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account edge policy err = %v, want ErrNotFound", err)
	}
	policy.Rules = []state.ProjectEnvironmentEdgeRule{}
	updated, err := fx.Store.PutProjectEnvironmentEdgePolicy(fx.Ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Rules) != 0 || !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("updated edge policy = %+v", updated)
	}
	got, err = fx.Store.GetProjectEnvironmentEdgePolicy(fx.Ctx, fx.Account.ID, app.ID, "staging")
	if err != nil || len(got.Rules) != 0 {
		t.Fatalf("replaced edge policy = %+v, err = %v", got, err)
	}
	if _, err := fx.Store.PutProjectEnvironmentEdgePolicy(fx.Ctx, state.ProjectEnvironmentEdgePolicy{
		AccountID: uuid.NewString(), ProjectID: project.ID, AppID: app.ID, EnvironmentSlug: "staging",
	}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account edge policy update err = %v, want ErrNotFound", err)
	}
}

func testProjectReconcileMultipleCrons(t *testing.T, fx *Fixture) {
	reconciler, ok := fx.Store.(state.ProjectReconcileStore)
	if !ok {
		t.Fatal("store does not implement ProjectReconcileStore")
	}
	project, err := fx.Store.CreateProject(fx.Ctx, state.Project{
		AccountID: fx.Account.ID, Slug: "cron-project-" + uuid.NewString()[:8],
		ScanSource: state.ProjectScanSourceCompose,
	})
	if err != nil {
		t.Fatal(err)
	}
	app, err := fx.Store.CreateApp(fx.Ctx, state.App{
		AccountID: fx.Account.ID, ProjectID: project.ID,
		Slug: "cron-app-" + uuid.NewString()[:8], WorkloadName: "api",
		Type: state.AppTypeFunction, Status: state.AppActive,
		RAMMB: 256, MaxConcurrency: 1, IdleTimeoutS: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	desired := []state.ProjectReconcileCron{
		{WorkloadName: "api", Schedule: "*/5 * * * *", Path: "/", Enabled: true},
		{WorkloadName: "api", Schedule: "0 12 * * *", Path: "/", Enabled: false},
	}
	limits := api.MustLimitsFor(api.PlanScale)
	if _, err := reconciler.ApplyProjectReconcile(fx.Ctx, project, nil, desired, state.ProjectScanSourceCompose, limits); err != nil {
		t.Fatal(err)
	}
	first, err := fx.Store.ListCronsForApp(fx.Ctx, app.ID)
	if err != nil || len(first) != 2 {
		t.Fatalf("first apply crons=%#v err=%v", first, err)
	}
	ids := make(map[string]string, len(first))
	for _, cron := range first {
		ids[cron.Schedule] = cron.ID
	}
	desired[0].Enabled = false
	if _, err := reconciler.ApplyProjectReconcile(fx.Ctx, project, nil, desired, state.ProjectScanSourceCompose, limits); err != nil {
		t.Fatal(err)
	}
	second, err := fx.Store.ListCronsForApp(fx.Ctx, app.ID)
	if err != nil || len(second) != 2 {
		t.Fatalf("second apply crons=%#v err=%v", second, err)
	}
	for _, cron := range second {
		if cron.ID != ids[cron.Schedule] || cron.Enabled {
			t.Errorf("reapplied cron=%#v, want stable ID and disabled state", cron)
		}
	}
}

func testSnapshotDeleteIntent(t *testing.T, fx *Fixture) {
	snapshot, err := fx.Store.CreateSnapshot(fx.Ctx, state.Snapshot{
		DeploymentID: fx.Deployment.ID,
		FCVersion:    "1.10.0",
		MemBytes:     64 << 20,
		DiskBytes:    8 << 20,
		StorageKey:   state.SnapMemKey(fx.Deployment.ID) + "/delete-conformance",
	})
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if pending, err := fx.Store.ListSnapshotsPendingDelete(fx.Ctx); err != nil || len(pending) != 0 {
		t.Fatalf("ListSnapshotsPendingDelete(initial) = (%+v, %v), want empty", pending, err)
	}
	if changed, err := fx.Store.MarkOldSnapshotsStale(fx.Ctx, []string{snapshot.ID}); err != nil || changed != 1 {
		t.Fatalf("MarkOldSnapshotsStale = (%d, %v), want (1, nil)", changed, err)
	}
	pending, err := fx.Store.ListSnapshotsPendingDelete(fx.Ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != snapshot.ID || !pending[0].Stale || !pending[0].DeletePending {
		t.Fatalf("ListSnapshotsPendingDelete(marked) = (%+v, %v), want one durable tombstone", pending, err)
	}
	if deleted, err := fx.Store.DeleteSnapshotsByID(fx.Ctx, []string{snapshot.ID}); err != nil || deleted != 1 {
		t.Fatalf("DeleteSnapshotsByID = (%d, %v), want (1, nil)", deleted, err)
	}
	if pending, err := fx.Store.ListSnapshotsPendingDelete(fx.Ctx); err != nil || len(pending) != 0 {
		t.Fatalf("ListSnapshotsPendingDelete(deleted) = (%+v, %v), want empty", pending, err)
	}
}

func testAppDeletionClaim(t *testing.T, fx *Fixture) {
	deadline := time.Now().UTC().Add(-time.Minute)
	if _, err := fx.Store.ScheduleAppDeletion(fx.Ctx, fx.App.ID, deadline); err != nil {
		t.Fatalf("ScheduleAppDeletion: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := fx.Store.ClaimAppDeletion(fx.Ctx, fx.App.ID); err != nil {
			t.Fatalf("ClaimAppDeletion attempt %d: %v", attempt, err)
		}
	}
	if _, err := fx.Store.RestoreApp(fx.Ctx, fx.App.ID, api.MustLimitsFor(api.PlanScale)); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("RestoreApp after purge claim = %v, want ErrConflict", err)
	}
	usageMinute := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	const usageMBSeconds = int64(264 * 60)
	if err := fx.Store.AppendUsage(fx.Ctx, fx.Account.ID, fx.App.ID, uuid.NewString(), usageMinute,
		usageMBSeconds, 0, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatalf("AppendUsage before purge: %v", err)
	}
	if err := fx.Store.DeleteAppPermanently(fx.Ctx, fx.App.ID); err != nil {
		t.Fatalf("DeleteAppPermanently: %v", err)
	}
	// ADR-1162: the purge keeps the app's usage rows; they are the
	// account's billing evidence for the month.
	usage, err := fx.Store.UsageByMonth(fx.Ctx, fx.Account.ID, usageMinute)
	if err != nil {
		t.Fatalf("UsageByMonth after purge: %v", err)
	}
	var retained int64
	for _, row := range usage {
		if row.AppID == fx.App.ID {
			retained += row.MBSeconds
		}
	}
	if retained != usageMBSeconds {
		t.Fatalf("purged app usage = %d mb_seconds, want %d retained", retained, usageMBSeconds)
	}
	if err := fx.Store.DeleteAppPermanently(fx.Ctx, fx.App.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("repeated DeleteAppPermanently = %v, want ErrNotFound", err)
	}
}

func testPreviewLifecycle(t *testing.T, fx *Fixture) {
	limits := api.MustLimitsFor(api.PlanPro)
	expiresAt := time.Date(2026, 9, 17, 10, 0, 0, 0, time.UTC)
	project, err := fx.Store.CreateProject(fx.Ctx, state.Project{
		AccountID: fx.Account.ID,
		Slug:      "preview-lifecycle-" + uuid.NewString()[:8],
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	create := func(slug string, prNumber int, workload string) state.App {
		app, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
			AccountID:        fx.Account.ID,
			ProjectID:        project.ID,
			Slug:             slug,
			WorkloadName:     workload,
			Type:             state.AppTypeApp,
			Runtime:          "node22",
			RAMMB:            limits.RAMMB,
			MaxConcurrency:   limits.MaxConcurrency,
			PreviewOfSlug:    fx.App.Slug,
			PreviewPrNumber:  prNumber,
			PreviewPrState:   state.PreviewPrStateOpen,
			PreviewExpiresAt: &expiresAt,
		}, limits)
		if err != nil {
			t.Fatalf("CreateAppIfUnderQuota(%s): %v", slug, err)
		}
		return app
	}
	developer := create("preview-dev-"+uuid.NewString()[:8], 0, "api")
	pr := create("preview-pr-"+uuid.NewString()[:8], 42, "api")

	byParent, err := fx.Store.PreviewAppsByParent(fx.Ctx, fx.Account.ID, fx.App.Slug)
	if err != nil {
		t.Fatalf("PreviewAppsByParent: %v", err)
	}
	if !containsAppIDs(byParent, developer.ID) || !containsAppIDs(byParent, pr.ID) {
		t.Fatalf("PreviewAppsByParent = %+v, want both preview apps", byParent)
	}
	byAccount, err := fx.Store.ListPreviewsForAccount(fx.Ctx, fx.Account.ID)
	if err != nil {
		t.Fatalf("ListPreviewsForAccount: %v", err)
	}
	if len(byAccount) != 2 || !containsAppIDs(byAccount, developer.ID) || !containsAppIDs(byAccount, pr.ID) {
		t.Fatalf("ListPreviewsForAccount = %+v, want exactly both preview apps", byAccount)
	}
	scoped, err := fx.Store.PreviewAppByProjectWorkload(fx.Ctx, fx.Account.ID, project.ID, 42, "api")
	if err != nil || scoped.ID != pr.ID {
		t.Fatalf("PreviewAppByProjectWorkload = (%+v, %v), want PR preview %q", scoped, err, pr.ID)
	}
	if _, err := fx.Store.PreviewAppByProjectWorkload(fx.Ctx, fx.Account.ID, project.ID, 0, "api"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("PreviewAppByProjectWorkload(developer) = %v, want ErrNotFound", err)
	}
	// A second preview of the PR that answers to the same service name makes
	// the name ambiguous; the lookup refuses it rather than pick one. Its
	// name differs only in DNS form: PostgreSQL refuses an exact duplicate.
	collider := create("preview-pr-"+uuid.NewString()[:8], 42, "API")
	if _, err := fx.Store.PreviewAppByProjectWorkload(fx.Ctx, fx.Account.ID, project.ID, 42, "api"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("PreviewAppByProjectWorkload(ambiguous) = %v, want ErrConflict", err)
	}
	if err := fx.Store.DeleteApp(fx.Ctx, collider.ID); err != nil {
		t.Fatalf("DeleteApp(collider): %v", err)
	}

	if _, err := fx.Store.SetPreviewPrState(fx.Ctx, pr.ID, "invalid"); !errors.Is(err, state.ErrInvalidPreviewPrState) {
		t.Fatalf("SetPreviewPrState(invalid) = %v, want ErrInvalidPreviewPrState", err)
	}
	closedDeadline := time.Date(2026, 9, 17, 11, 0, 0, 0, time.UTC)
	updated, err := fx.Store.ClosePRPreview(fx.Ctx, pr.ID, closedDeadline)
	if err != nil {
		t.Fatalf("ClosePRPreview: %v", err)
	}
	if updated.PreviewPrState != state.PreviewPrStateClosed || updated.PreviewExpiresAt == nil || !updated.PreviewExpiresAt.Equal(closedDeadline) {
		t.Fatalf("closed preview = state %q expiry %v, want closed at %v", updated.PreviewPrState, updated.PreviewExpiresAt, closedDeadline)
	}
	replayedClose, err := fx.Store.ClosePRPreview(fx.Ctx, pr.ID, closedDeadline.Add(time.Hour))
	if err != nil {
		t.Fatalf("ClosePRPreview replay: %v", err)
	}
	if replayedClose.PreviewExpiresAt == nil || !replayedClose.PreviewExpiresAt.Equal(closedDeadline) {
		t.Fatalf("replayed close deadline = %v, want original %v", replayedClose.PreviewExpiresAt, closedDeadline)
	}

	commentedAt := time.Date(2026, 9, 17, 11, 0, 0, 0, time.UTC)
	commented, err := fx.Store.StampPreviewDestroyCommentedAt(fx.Ctx, pr.ID, commentedAt)
	if err != nil {
		t.Fatalf("StampPreviewDestroyCommentedAt: %v", err)
	}
	if commented.PreviewDestroyCommentedAt == nil || !commented.PreviewDestroyCommentedAt.Equal(commentedAt) {
		t.Fatalf("PreviewDestroyCommentedAt = %v, want %v", commented.PreviewDestroyCommentedAt, commentedAt)
	}

	teardown, err := fx.Store.ListPreviewsForTeardown(fx.Ctx, time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC), 1)
	if err != nil {
		t.Fatalf("ListPreviewsForTeardown: %v", err)
	}
	if len(teardown) != 1 {
		t.Fatalf("ListPreviewsForTeardown = %d rows, want bounded result of 1", len(teardown))
	}
}

func containsAppIDs(apps []state.App, want string) bool {
	for _, app := range apps {
		if app.ID == want {
			return true
		}
	}
	return false
}

func testPreviewTeardownClaim(t *testing.T, fx *Fixture) {
	now := time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC)
	expiry := now.Add(-time.Hour)
	preview, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID: fx.Account.ID, Slug: "claim-preview-" + uuid.NewString()[:8],
		Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1,
		PreviewOfSlug: fx.App.Slug, PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateStale, PreviewExpiresAt: &expiry,
	}, api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota: %v", err)
	}
	if _, err := fx.Store.RefreshPRPreview(fx.Ctx, preview.ID, now.Add(time.Hour)); err != nil {
		t.Fatalf("RefreshPRPreview: %v", err)
	}
	if _, err := fx.Store.ClaimPreviewTeardown(fx.Ctx, preview, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("claim from stale snapshot = %v, want ErrNotFound", err)
	}
	current, err := fx.Store.SetPreviewPrState(fx.Ctx, preview.ID, state.PreviewPrStateStale)
	if err != nil {
		t.Fatalf("SetPreviewPrState(stale): %v", err)
	}
	claimed, err := fx.Store.ClaimPreviewTeardown(fx.Ctx, current, now)
	if err != nil || claimed.PreviewPrState != state.PreviewPrStateTearingDown {
		t.Fatalf("ClaimPreviewTeardown = (%+v, %v)", claimed, err)
	}
	if _, err := fx.Store.RefreshPRPreview(fx.Ctx, preview.ID, now.Add(time.Hour)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("refresh after claim = %v, want ErrNotFound", err)
	}
	if _, err := fx.Store.ClaimPreviewTeardown(fx.Ctx, claimed, now); err != nil {
		t.Fatalf("retry claim: %v", err)
	}
}

func testPRPreviewLease(t *testing.T, fx *Fixture) {
	limits := api.MustLimitsFor(api.PlanPro)
	oldExpiry := time.Date(2026, 9, 17, 10, 0, 0, 0, time.UTC)
	developer, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID:        fx.Account.ID,
		Slug:             "dev-preview-" + uuid.NewString()[:8],
		Type:             state.AppTypeApp,
		Runtime:          "node22",
		RAMMB:            limits.RAMMB,
		MaxConcurrency:   limits.MaxConcurrency,
		PreviewOfSlug:    fx.App.Slug,
		PreviewPrState:   state.PreviewPrStateClosed,
		PreviewExpiresAt: &oldExpiry,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota(developer preview): %v", err)
	}

	newExpiry := time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC)
	refreshedDeveloper, err := fx.Store.RefreshDevSession(fx.Ctx, developer.ID, newExpiry)
	if err != nil {
		t.Fatalf("RefreshDevSession: %v", err)
	}
	if refreshedDeveloper.PreviewPrState != state.PreviewPrStateOpen {
		t.Fatalf("developer PreviewPrState after refresh = %q, want %q", refreshedDeveloper.PreviewPrState, state.PreviewPrStateOpen)
	}
	if refreshedDeveloper.PreviewExpiresAt == nil || !refreshedDeveloper.PreviewExpiresAt.Equal(newExpiry) {
		t.Fatalf("developer PreviewExpiresAt after refresh = %v, want %v", refreshedDeveloper.PreviewExpiresAt, newExpiry)
	}
	if _, err := fx.Store.RefreshDevSession(fx.Ctx, fx.App.ID, newExpiry); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("RefreshDevSession(production app) = %v, want ErrNotFound", err)
	}

	preview, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID:        fx.Account.ID,
		Slug:             "pr-42-" + uuid.NewString()[:8],
		Type:             state.AppTypeApp,
		Runtime:          "node22",
		RAMMB:            limits.RAMMB,
		MaxConcurrency:   limits.MaxConcurrency,
		PreviewOfSlug:    fx.App.Slug,
		PreviewPrNumber:  42,
		PreviewPrState:   state.PreviewPrStateClosed,
		PreviewExpiresAt: &oldExpiry,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota(preview): %v", err)
	}

	refreshed, err := fx.Store.RefreshPRPreview(fx.Ctx, preview.ID, newExpiry)
	if err != nil {
		t.Fatalf("RefreshPRPreview: %v", err)
	}
	if refreshed.PreviewPrState != state.PreviewPrStateOpen {
		t.Fatalf("PreviewPrState after refresh = %q, want %q", refreshed.PreviewPrState, state.PreviewPrStateOpen)
	}
	if refreshed.PreviewExpiresAt == nil || !refreshed.PreviewExpiresAt.Equal(newExpiry) {
		t.Fatalf("PreviewExpiresAt after refresh = %v, want %v", refreshed.PreviewExpiresAt, newExpiry)
	}

	if _, err := fx.Store.RefreshPRPreview(fx.Ctx, fx.App.ID, newExpiry); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("RefreshPRPreview(production app) = %v, want ErrNotFound", err)
	}
}

func testRetainedLayersAndDeletionArtifacts(t *testing.T, fx *Fixture) {
	const (
		rootfsKey  = "conformance/layers/rootfs.ext4"
		sidecarKey = "conformance/layers/proxy.ext4"
	)
	if err := fx.Store.SetDeploymentRootfs(fx.Ctx, fx.Deployment.ID, "/srv/fc/rootfs.ext4", rootfsKey, 10); err != nil {
		t.Fatalf("SetDeploymentRootfs: %v", err)
	}
	if _, err := fx.Store.SetDeploymentSidecarLayer(fx.Ctx, state.DeploymentSidecarLayer{
		DeploymentID:  fx.Deployment.ID,
		SidecarName:   "proxy",
		StorageKey:    sidecarKey,
		Bytes:         5,
		ContentDigest: "sha256:conformance-sidecar",
	}); err != nil {
		t.Fatalf("SetDeploymentSidecarLayer: %v", err)
	}
	retained, err := fx.Store.RetainedLayerBytes(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("RetainedLayerBytes: %v", err)
	}
	if retained != 15 {
		t.Fatalf("RetainedLayerBytes = %d, want 15", retained)
	}
	artifacts, err := fx.Store.ListAppDeletionArtifacts(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("ListAppDeletionArtifacts: %v", err)
	}
	got := make(map[string]int64, len(artifacts))
	for _, artifact := range artifacts {
		got[artifact.Key] = artifact.Bytes
	}
	if len(got) != 2 || got[rootfsKey] != 10 || got[sidecarKey] != 5 {
		t.Fatalf("deletion artifacts = %+v, want rootfs=10 and sidecar=5", got)
	}
}

func testParkedInstanceRetention(t *testing.T, fx *Fixture) {
	now := time.Date(2026, 9, 13, 18, 0, 0, 0, time.UTC)
	create := func(label string) state.Instance {
		t.Helper()
		ins, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
			string(state.StateRunning), 256, fx.Node.ID, uuid.NewString())
		if err != nil {
			t.Fatalf("CreateInstance(%s): %v", label, err)
		}
		return ins
	}
	oldest := create("oldest")
	older := create("older")
	recent := create("recent")
	waking := create("waking")
	leasedParked := create("leased-parked")
	for _, row := range []struct {
		instance state.Instance
		parkedAt time.Time
	}{
		{oldest, now.Add(-50 * 24 * time.Hour)},
		{older, now.Add(-40 * 24 * time.Hour)},
		{recent, now.Add(-time.Hour)},
		{waking, now.Add(-60 * 24 * time.Hour)},
	} {
		if err := fx.Store.UpdateInstanceStateWithTimestamp(fx.Ctx, row.instance.ID, string(state.StateParked), row.parkedAt); err != nil {
			t.Fatalf("park %s: %v", row.instance.ID, err)
		}
	}
	if err := fx.Store.UpdateInstanceStateIf(fx.Ctx, waking.ID, string(state.StateParked), string(state.StateWaking)); err != nil {
		t.Fatalf("move recovery row to waking: %v", err)
	}
	if err := fx.Store.MarkInstanceMigrating(fx.Ctx, leasedParked.ID, fx.Node.ID, "lease-retention-conformance"); err != nil {
		t.Fatalf("MarkInstanceMigrating: %v", err)
	}
	if err := fx.Store.UpdateInstanceStateWithTimestamp(fx.Ctx, leasedParked.ID, string(state.StateParked), now.Add(-60*24*time.Hour)); err != nil {
		t.Fatalf("leave leased row parked: %v", err)
	}

	snapshot, err := fx.Store.CreateSnapshot(fx.Ctx, state.Snapshot{
		DeploymentID: fx.Deployment.ID,
		FCVersion:    "1.10.0",
		MemBytes:     256 << 20,
		DiskBytes:    64 << 20,
		StorageKey:   state.SnapMemKey(fx.Deployment.ID) + "/retention-conformance",
	})
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if err := fx.Store.MarkDeploymentSuperseded(fx.Ctx, fx.Deployment.ID); err != nil {
		t.Fatalf("MarkDeploymentSuperseded: %v", err)
	}

	deleted, err := fx.Store.DeleteParkedInstancesOlderThan(fx.Ctx, now.Add(-30*24*time.Hour), 1)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteParkedInstancesOlderThan(first) = (%d, %v), want (1, nil)", deleted, err)
	}
	if _, err := fx.Store.InstanceByID(fx.Ctx, oldest.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("oldest parked row survived bounded delete: %v", err)
	}
	deleted, err = fx.Store.DeleteParkedInstancesOlderThan(fx.Ctx, now.Add(-30*24*time.Hour), 10)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteParkedInstancesOlderThan(second) = (%d, %v), want (1, nil)", deleted, err)
	}
	for _, id := range []string{recent.ID, waking.ID, leasedParked.ID} {
		if _, err := fx.Store.InstanceByID(fx.Ctx, id); err != nil {
			t.Fatalf("recent/recovery row %s was deleted: %v", id, err)
		}
	}
	latest, err := fx.Store.LatestSnapshot(fx.Ctx, fx.Deployment.ID)
	if err != nil || latest.ID != snapshot.ID {
		t.Fatalf("LatestSnapshot after instance cleanup = (%+v, %v), want id=%s", latest, err, snapshot.ID)
	}
}

func testAccountDeployRateWindow(t *testing.T, fx *Fixture) {
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	initial, err := fx.Store.ReadAccountDeployRate(fx.Ctx, fx.Account.ID, 2, now)
	if err != nil {
		t.Fatalf("ReadAccountDeployRate(initial): %v", err)
	}
	if initial.Used != 0 || initial.Remaining != 2 || !initial.Allowed || !initial.WindowStart.Equal(now) {
		t.Fatalf("initial deploy rate = %+v, want used=0 remaining=2 allowed with window=%s", initial, now)
	}
	first, err := fx.Store.ConsumeAccountDeployRate(fx.Ctx, fx.Account.ID, 2, now)
	if err != nil {
		t.Fatalf("ConsumeAccountDeployRate(first): %v", err)
	}
	second, err := fx.Store.ConsumeAccountDeployRate(fx.Ctx, fx.Account.ID, 2, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("ConsumeAccountDeployRate(second): %v", err)
	}
	blocked, err := fx.Store.ConsumeAccountDeployRate(fx.Ctx, fx.Account.ID, 2, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("ConsumeAccountDeployRate(blocked): %v", err)
	}
	if !first.Allowed || !second.Allowed || blocked.Allowed || blocked.Used != 2 || blocked.Remaining != 0 {
		t.Fatalf("deploy admissions = first=%+v second=%+v blocked=%+v", first, second, blocked)
	}
	reset, err := fx.Store.ReadAccountDeployRate(fx.Ctx, fx.Account.ID, 2, now.Add(state.AccountDeployRateWindow))
	if err != nil {
		t.Fatalf("ReadAccountDeployRate(reset): %v", err)
	}
	if reset.Used != 0 || reset.Remaining != 2 || !reset.WindowStart.Equal(now.Add(state.AccountDeployRateWindow)) {
		t.Fatalf("reset deploy rate = %+v", reset)
	}
}

func testPublishInstanceRuntime(t *testing.T, fx *Fixture) {
	instance, err := fx.Store.CreateInstance(
		fx.Ctx, fx.App.ID, fx.Deployment.ID, string(state.StateColdBooting),
		256, fx.Node.ID, "",
	)
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	published, err := fx.Store.PublishInstanceRuntime(
		fx.Ctx, instance.ID, string(state.StateColdBooting),
		"fc-conformance", "10.99.0.8", 20008,
	)
	if err != nil {
		t.Fatalf("PublishInstanceRuntime: %v", err)
	}
	if published.State != string(state.StateRunning) || published.Netns != "fc-conformance" || published.HostIP != "10.99.0.8" || published.GuestUID != 20008 || published.StartedAt.IsZero() {
		t.Fatalf("published runtime = %+v", published)
	}
	if _, err := fx.Store.PublishInstanceRuntime(
		fx.Ctx, instance.ID, string(state.StateColdBooting),
		"stale", "10.99.0.9", 20009,
	); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale PublishInstanceRuntime error = %v, want ErrConflict", err)
	}
}

func testStartupCPUBoostReservation(t *testing.T, fx *Fixture) {
	configuredCPU := 250
	if _, err := fx.Store.UpdateApp(fx.Ctx, fx.App.ID, state.UpdateAppParams{CPUMillicores: &configuredCPU}); err != nil {
		t.Fatalf("UpdateApp(cpu_millicores): %v", err)
	}
	instance, err := fx.Store.CreateInstance(
		fx.Ctx, fx.App.ID, fx.Deployment.ID, string(state.StateRunning),
		256, fx.Node.ID, "",
	)
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	// PostgreSQL stores timestamptz at microsecond precision.
	until := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	if err := fx.Store.SetInstanceStartupCPUBoostUntil(fx.Ctx, instance.ID, &until); err != nil {
		t.Fatalf("SetInstanceStartupCPUBoostUntil: %v", err)
	}
	active, err := fx.Store.ListActiveInstanceStartupCPUBoosts(fx.Ctx, time.Now())
	if err != nil {
		t.Fatalf("ListActiveInstanceStartupCPUBoosts: %v", err)
	}
	if got := active[instance.ID]; !got.Equal(until) {
		t.Fatalf("active reservation deadline = %v, want %v", got, until)
	}
	cpuUsage, ok := fx.Store.(state.ComputeNodeCPUUsageBatcher)
	if !ok {
		t.Fatal("store does not implement ComputeNodeCPUUsageBatcher")
	}
	usedCPU, err := cpuUsage.ComputeNodeUsedCPUMillicoresByNode(fx.Ctx, []string{fx.Node.ID})
	if err != nil {
		t.Fatalf("ComputeNodeUsedCPUMillicoresByNode during boost: %v", err)
	}
	if usedCPU[fx.Node.ID] != int64(api.DefaultAppCPUMillicores) {
		t.Fatalf("CPU aggregate during boost = %d, want %d", usedCPU[fx.Node.ID], api.DefaultAppCPUMillicores)
	}

	if err := fx.Store.SetInstanceStartupCPUBoostUntil(fx.Ctx, instance.ID, nil); err != nil {
		t.Fatalf("clear startup CPU reservation: %v", err)
	}
	active, err = fx.Store.ListActiveInstanceStartupCPUBoosts(fx.Ctx, time.Now())
	if err != nil {
		t.Fatalf("ListActiveInstanceStartupCPUBoosts after clear: %v", err)
	}
	if _, ok := active[instance.ID]; ok {
		t.Fatalf("cleared startup CPU reservation remains active: %v", active[instance.ID])
	}
	usedCPU, err = cpuUsage.ComputeNodeUsedCPUMillicoresByNode(fx.Ctx, []string{fx.Node.ID})
	if err != nil {
		t.Fatalf("ComputeNodeUsedCPUMillicoresByNode after clear: %v", err)
	}
	if usedCPU[fx.Node.ID] != int64(configuredCPU) {
		t.Fatalf("CPU aggregate after clear = %d, want %d", usedCPU[fx.Node.ID], configuredCPU)
	}
}

func testJobTaskTerminalLogs(t *testing.T, fx *Fixture) {
	job, err := fx.Store.JobCreate(
		fx.Ctx, fx.Account.ID, "logs-"+uuid.NewString()[:8], "batch",
		"ghcr.io/onebox-faas/conformance:latest", []string{"/bin/true"},
		128, 60, 1, 0, nil,
	)
	if err != nil {
		t.Fatalf("JobCreate: %v", err)
	}
	parallelism := 1
	run, tasks, err := fx.Store.JobRunCreate(
		fx.Ctx, job.ID, fx.Account.ID, "manual", &parallelism,
		nil, nil, nil, 1,
	)
	if err != nil {
		t.Fatalf("JobRunCreate: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("JobRunCreate tasks = %d, want 1", len(tasks))
	}
	finished := time.Date(2026, 9, 12, 12, 30, 0, 0, time.UTC)
	if err := fx.Store.JobTaskMarkTerminalWithLogs(
		fx.Ctx, run.ID, tasks[0].TaskIndex, "succeeded", 0,
		"", "", "hello from task\n", true, finished,
	); err != nil {
		t.Fatalf("JobTaskMarkTerminalWithLogs: %v", err)
	}
	got, err := fx.Store.JobTaskGet(fx.Ctx, run.ID, tasks[0].TaskIndex)
	if err != nil {
		t.Fatalf("JobTaskGet: %v", err)
	}
	if got.Status != "succeeded" || got.ExitCode == nil || *got.ExitCode != 0 || got.LogContent != "hello from task\n" || !got.LogTruncated || got.FinishedAt == nil {
		t.Fatalf("terminal task = %+v", got)
	}
	if err := fx.Store.JobTaskMarkTerminalWithLogs(
		fx.Ctx, run.ID, tasks[0].TaskIndex, "failed", 1,
		"user_error", "late", "replacement", false, finished.Add(time.Second),
	); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("terminal replay error = %v, want ErrNotFound", err)
	}
}

// adr: 099 — a failed VM boot consumes the task's retry budget, and a late
// guest exit cannot settle a replacement claim. Both stores must agree.
func testJobBootFailureBudget(t *testing.T, fx *Fixture) {
	job, err := fx.Store.JobCreate(
		fx.Ctx, fx.Account.ID, "boot-"+uuid.NewString()[:8], "batch",
		"ghcr.io/onebox-faas/conformance:latest", []string{"/bin/true"},
		128, 60, 1, 0, nil,
	)
	if err != nil {
		t.Fatalf("JobCreate: %v", err)
	}
	parallelism := 1
	run, tasks, err := fx.Store.JobRunCreate(fx.Ctx, job.ID, fx.Account.ID, "manual", &parallelism, nil, nil, nil, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("JobRunCreate: tasks=%d err=%v", len(tasks), err)
	}
	claim := func() (string, string) {
		t.Helper()
		instanceID, leaseToken := uuid.NewString(), uuid.NewString()
		_, err := fx.Store.CreateAndClaimJobInstance(fx.Ctx, instanceID, job.ID, run.ID, tasks[0].TaskIndex,
			"cold_booting", 128, fx.Node.ID, instanceID, leaseToken, time.Now().Add(5*time.Minute), fx.Node.ID)
		if err != nil {
			t.Fatalf("CreateAndClaimJobInstance: %v", err)
		}
		return instanceID, leaseToken
	}
	firstID, firstToken := claim()
	next := time.Now().Add(time.Minute)
	retried, err := fx.Store.JobTaskFailBoot(fx.Ctx, run.ID, tasks[0].TaskIndex, firstID, firstToken, 1, next, "artifact unavailable")
	if err != nil || !retried {
		t.Fatalf("first JobTaskFailBoot: retried=%v err=%v", retried, err)
	}
	task, err := fx.Store.JobTaskGet(fx.Ctx, run.ID, tasks[0].TaskIndex)
	if err != nil || task.Status != "queued" || task.Attempt != 2 || task.InstanceID != nil || task.NextAttemptAt == nil || task.ErrorClass == nil || *task.ErrorClass != "infra" {
		t.Fatalf("retried task=%+v err=%v", task, err)
	}
	if err := fx.Store.JobTaskCompleteClaimedWithLogs(fx.Ctx, run.ID, tasks[0].TaskIndex, firstID, firstToken,
		"succeeded", 0, "", "", "late output", false, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("late exit after retry: %v, want ErrNotFound", err)
	}
	secondID, secondToken := claim()
	if _, err := fx.Store.JobTaskFailBoot(fx.Ctx, run.ID, tasks[0].TaskIndex, firstID, firstToken, 1, next, "stale boot"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("old boot failure after replacement: %v, want ErrNotFound", err)
	}
	if err := fx.Store.JobTaskCompleteClaimedWithLogs(fx.Ctx, run.ID, tasks[0].TaskIndex, firstID, firstToken,
		"succeeded", 0, "", "", "late output", false, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("old exit after replacement: %v, want ErrNotFound", err)
	}
	retried, err = fx.Store.JobTaskFailBoot(fx.Ctx, run.ID, tasks[0].TaskIndex, secondID, secondToken, 1, next, "artifact unavailable")
	if err != nil || retried {
		t.Fatalf("exhausted JobTaskFailBoot: retried=%v err=%v", retried, err)
	}
	task, err = fx.Store.JobTaskGet(fx.Ctx, run.ID, tasks[0].TaskIndex)
	if err != nil || task.Status != "failed" || task.Attempt != 2 || task.FinishedAt == nil || task.ErrorClass == nil || *task.ErrorClass != "infra" || task.ErrorMessage == nil || *task.ErrorMessage != "artifact unavailable" {
		t.Fatalf("terminal task=%+v err=%v", task, err)
	}
}

// adr: 099 — reaping must fence the stale lease, retry within budget, and
// dead-letter after the final attempt.
func testJobTaskReapClaimed(t *testing.T, fx *Fixture) {
	job, err := fx.Store.JobCreate(
		fx.Ctx, fx.Account.ID, "reap-"+uuid.NewString()[:8], "batch",
		"ghcr.io/onebox-faas/conformance:latest", []string{"/bin/true"},
		128, 60, 1, 1, nil,
	)
	if err != nil {
		t.Fatalf("JobCreate: %v", err)
	}
	run, tasks, err := fx.Store.JobRunCreate(fx.Ctx, job.ID, fx.Account.ID, "manual", nil, nil, nil, nil, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("JobRunCreate: tasks=%d err=%v", len(tasks), err)
	}
	expired := time.Now().UTC().Add(-time.Minute)
	cutoff := time.Now().UTC().Add(-30 * time.Second)
	instance1 := uuid.NewString()
	if _, err := fx.Store.CreateJobInstance(fx.Ctx, instance1, job.ID, run.ID, 0,
		string(state.StateColdBooting), 128, fx.Node.ID, ""); err != nil {
		t.Fatalf("first CreateJobInstance: %v", err)
	}
	lease1 := uuid.NewString()
	if err := fx.Store.JobTaskMarkClaimed(fx.Ctx, run.ID, 0, instance1, lease1, expired, fx.Node.ID); err != nil {
		t.Fatalf("first JobTaskMarkClaimed: %v", err)
	}
	if _, err := fx.Store.JobTaskReapClaimed(fx.Ctx, run.ID, 0, lease1, expired.Add(-time.Second), 1, time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("premature reap: %v, want ErrNotFound", err)
	}
	retry, err := fx.Store.JobTaskReapClaimed(fx.Ctx, run.ID, 0, lease1, cutoff, 1, time.Now().UTC())
	if err != nil || !retry {
		t.Fatalf("first reap: retry=%v err=%v, want retry", retry, err)
	}
	task, err := fx.Store.JobTaskGet(fx.Ctx, run.ID, 0)
	if err != nil || task.Status != "queued" || task.Attempt != 2 || task.LeaseToken != nil {
		t.Fatalf("retried task: %+v, %v", task, err)
	}
	instance2 := uuid.NewString()
	if _, err := fx.Store.CreateJobInstance(fx.Ctx, instance2, job.ID, run.ID, 0,
		string(state.StateColdBooting), 128, fx.Node.ID, ""); err != nil {
		t.Fatalf("second CreateJobInstance: %v", err)
	}
	lease2 := uuid.NewString()
	if err := fx.Store.JobTaskMarkClaimed(fx.Ctx, run.ID, 0, instance2, lease2, expired, fx.Node.ID); err != nil {
		t.Fatalf("second JobTaskMarkClaimed: %v", err)
	}
	retry, err = fx.Store.JobTaskReapClaimed(fx.Ctx, run.ID, 0, lease2, cutoff, 1, time.Now().UTC())
	if err != nil || retry {
		t.Fatalf("final reap: retry=%v err=%v, want terminal", retry, err)
	}
	run, err = fx.Store.JobRunGetByID(fx.Ctx, run.ID)
	if err != nil || run.AggregateStatus != "dead_letter" || run.TasksFailed != 1 || run.DeadLetterCount != 1 {
		t.Fatalf("settled run: %+v, %v", run, err)
	}
}

func testJobTaskDeferQueued(t *testing.T, fx *Fixture) {
	job, err := fx.Store.JobCreate(
		fx.Ctx, fx.Account.ID, "defer-"+uuid.NewString()[:8], "batch",
		"ghcr.io/onebox-faas/conformance:latest", []string{"/bin/true"},
		128, 60, 1, 0, nil,
	)
	if err != nil {
		t.Fatalf("JobCreate: %v", err)
	}
	run, tasks, err := fx.Store.JobRunCreate(fx.Ctx, job.ID, fx.Account.ID, "manual", nil, nil, nil, nil, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("JobRunCreate = %+v, %v", tasks, err)
	}
	until := time.Now().UTC().Add(2 * time.Minute)
	if err := fx.Store.JobTaskDeferQueued(fx.Ctx, run.ID, 0, 1, until); err != nil {
		t.Fatalf("JobTaskDeferQueued: %v", err)
	}
	got, err := fx.Store.JobTaskGet(fx.Ctx, run.ID, 0)
	if err != nil || got.Status != "queued" || got.Attempt != 1 || got.NextAttemptAt == nil || got.NextAttemptAt.Before(time.Now().Add(time.Minute)) {
		t.Fatalf("deferred task = %+v, %v", got, err)
	}
	if err := fx.Store.JobTaskDeferQueued(fx.Ctx, run.ID, 0, 1, time.Now().Add(time.Second)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("shorten deferred task = %v, want ErrNotFound", err)
	}
	if err := fx.Store.JobTaskDeferQueued(fx.Ctx, run.ID, 0, 2, time.Now().Add(time.Second)); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stale attempt = %v, want ErrNotFound", err)
	}
}

// adr: 367 — completed attempts retain input identity, failed inputs can be
// replayed, and an unstarted flexible task expires after its admission window.
func testJobAttemptReplayAndFlexibleExpiry(t *testing.T, fx *Fixture) {
	job, err := fx.Store.JobCreate(fx.Ctx, fx.Account.ID, "replay-"+uuid.NewString()[:8], "batch",
		"ghcr.io/onebox-faas/conformance:latest", []string{"/bin/true"}, 128, 60, 2, 0, nil)
	if err != nil {
		t.Fatalf("JobCreate: %v", err)
	}
	materializer, ok := fx.Store.(interface {
		JobSetImageMaterialization(context.Context, string, string, string, string, string, string) (state.Job, error)
	})
	if !ok {
		t.Fatal("store does not implement job image materialization")
	}
	if _, err := materializer.JobSetImageMaterialization(fx.Ctx, job.ID, job.ImageRef, "ready",
		"sha256:"+strings.Repeat("a", 64), "jobs/conformance.ext4", ""); err != nil {
		t.Fatalf("JobSetImageMaterialization: %v", err)
	}
	run, tasks, err := fx.Store.JobRunCreate(fx.Ctx, job.ID, fx.Account.ID, "manual", nil, nil, nil, nil, 2,
		state.JobRunOptions{Inputs: []state.JobInput{{ID: "first", Ref: "obj-first"}, {ID: "second", Ref: "obj-second"}}})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("JobRunCreate: tasks=%+v err=%v", tasks, err)
	}
	if err := fx.Store.JobTaskMarkTerminal(fx.Ctx, run.ID, 0, "failed", 1, "user_error", "bad input", time.Now()); err != nil {
		t.Fatalf("failed task: %v", err)
	}
	if err := fx.Store.JobTaskMarkTerminal(fx.Ctx, run.ID, 1, "succeeded", 0, "", "", time.Now()); err != nil {
		t.Fatalf("succeeded task: %v", err)
	}
	if _, err := fx.Store.JobRunRecompute(fx.Ctx, run.ID); err != nil {
		t.Fatalf("JobRunRecompute: %v", err)
	}
	attempts, err := fx.Store.JobTaskAttemptList(fx.Ctx, run.ID, 0, 10, 0)
	if err != nil || len(attempts) != 1 || attempts[0].Attempt != 1 || attempts[0].InputID != "first" || attempts[0].Status != "failed" {
		t.Fatalf("JobTaskAttemptList: attempts=%+v err=%v", attempts, err)
	}
	replay, replayTasks, err := fx.Store.JobRunReplayFailed(fx.Ctx, run.ID, fx.Account.ID)
	if err != nil || replay.SourceRunID == nil || *replay.SourceRunID != run.ID || len(replayTasks) != 1 ||
		replayTasks[0].InputID != "first" || replayTasks[0].SourceTaskIndex == nil || *replayTasks[0].SourceTaskIndex != 0 {
		t.Fatalf("JobRunReplayFailed: replay=%+v tasks=%+v err=%v", replay, replayTasks, err)
	}
	if _, _, err := fx.Store.JobRunReplayFailed(fx.Ctx, run.ID, uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account replay: %v, want ErrNotFound", err)
	}
	eligible, latest := time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(time.Minute)
	flexible, _, err := fx.Store.JobRunCreate(fx.Ctx, job.ID, fx.Account.ID, "manual", nil, nil, nil, nil, 1,
		state.JobRunOptions{ExecutionClass: "flexible", EligibleAt: &eligible, LatestStartAt: &latest})
	if err != nil {
		t.Fatalf("flexible JobRunCreate: %v", err)
	}
	expired, err := fx.Store.JobTaskExpireUnstarted(fx.Ctx, latest.Add(time.Second))
	if err != nil || len(expired) != 1 || expired[0] != flexible.ID {
		t.Fatalf("JobTaskExpireUnstarted: runs=%+v err=%v", expired, err)
	}
	task, err := fx.Store.JobTaskGet(fx.Ctx, flexible.ID, 0)
	if err != nil || task.Status != "cancelled" || task.FinishedAt == nil {
		t.Fatalf("expired task: %+v err=%v", task, err)
	}
	if again, err := fx.Store.JobTaskExpireUnstarted(fx.Ctx, latest.Add(time.Minute)); err != nil || len(again) != 0 {
		t.Fatalf("second expiry: runs=%+v err=%v", again, err)
	}
}

func testActiveJobRuns(t *testing.T, fx *Fixture) {
	createJob := func(accountID, name string) state.Job {
		t.Helper()
		job, err := fx.Store.JobCreate(
			fx.Ctx,
			accountID,
			name,
			"batch",
			"ghcr.io/onebox-faas/conformance:latest",
			[]string{"/bin/true"},
			128,
			60,
			1,
			0,
			nil,
		)
		if err != nil {
			t.Fatalf("JobCreate(%s): %v", accountID, err)
		}
		return job
	}
	createRun := func(job state.Job) state.JobRun {
		t.Helper()
		parallelism := job.MaxParallelism
		run, tasks, err := fx.Store.JobRunCreate(
			fx.Ctx, job.ID, job.AccountID, "manual", &parallelism, nil, nil, nil, 1,
		)
		if err != nil {
			t.Fatalf("JobRunCreate(%s): %v", job.ID, err)
		}
		if len(tasks) != 1 || tasks[0].RunID != run.ID || tasks[0].Status != "queued" {
			t.Fatalf("JobRunCreate(%s) tasks = %+v, want one queued task for run %s", job.ID, tasks, run.ID)
		}
		return run
	}

	job := createJob(fx.Account.ID, "active-"+uuid.NewString()[:8])
	activeRun := createRun(job)
	terminalRun := createRun(job)
	cancelled, err := fx.Store.JobRunCancel(fx.Ctx, terminalRun.ID)
	if err != nil {
		t.Fatalf("JobRunCancel(%s): %v", terminalRun.ID, err)
	}
	if cancelled.AggregateStatus != "cancelled" || cancelled.TasksCancelled != 1 || cancelled.FinishedAt == nil {
		t.Fatalf("JobRunCancel(%s) = %+v, want a finished cancelled run with one cancelled task", terminalRun.ID, cancelled)
	}

	foreignAccount, err := fx.Store.CreateAccount(
		fx.Ctx, "active-foreign-"+uuid.NewString()+"@example.com", api.PlanPro,
	)
	if err != nil {
		t.Fatalf("CreateAccount(foreign): %v", err)
	}
	foreignRun := createRun(createJob(foreignAccount.ID, "active-foreign-"+uuid.NewString()[:8]))

	accountRuns, err := fx.Store.JobRunListActive(fx.Ctx, fx.Account.ID, 10, 0)
	if err != nil {
		t.Fatalf("JobRunListActive(account): %v", err)
	}
	if len(accountRuns) != 1 || accountRuns[0].ID != activeRun.ID {
		t.Fatalf("JobRunListActive(account) = %+v, want only run %s", accountRuns, activeRun.ID)
	}

	fleetRuns, err := fx.Store.JobRunListActive(fx.Ctx, "", 10, 0)
	if err != nil {
		t.Fatalf("JobRunListActive(fleet): %v", err)
	}
	want := map[string]bool{activeRun.ID: true, foreignRun.ID: true}
	for _, run := range fleetRuns {
		delete(want, run.ID)
		if run.ID == terminalRun.ID {
			t.Errorf("terminal run %s leaked into active fleet results", terminalRun.ID)
		}
	}
	if len(fleetRuns) != 2 || len(want) != 0 {
		t.Fatalf("JobRunListActive(fleet) = %+v, want active runs %s and %s", fleetRuns, activeRun.ID, foreignRun.ID)
	}
}

func testBillingIdentity(t *testing.T, fx *Fixture) {
	identity := state.BillingIdentity{
		AccountID:      fx.Account.ID,
		Provider:       "paddle",
		CustomerID:     "ctm_conformance_" + uuid.NewString(),
		SubscriptionID: "sub_conformance_" + uuid.NewString(),
	}
	if err := fx.Store.UpsertBillingIdentity(fx.Ctx, identity); err != nil {
		t.Fatalf("UpsertBillingIdentity: %v", err)
	}
	got, err := fx.Store.BillingIdentity(fx.Ctx, fx.Account.ID, "paddle")
	if err != nil {
		t.Fatalf("BillingIdentity: %v", err)
	}
	if got.CustomerID != identity.CustomerID || got.SubscriptionID != identity.SubscriptionID || got.CreatedAt.IsZero() {
		t.Fatalf("BillingIdentity = %+v, want customer=%q subscription=%q with timestamps", got, identity.CustomerID, identity.SubscriptionID)
	}
	resolved, err := fx.Store.AccountByBillingCustomerID(fx.Ctx, "paddle", identity.CustomerID)
	if err != nil || resolved.ID != fx.Account.ID {
		t.Fatalf("AccountByBillingCustomerID = (%+v, %v), want account=%s", resolved, err, fx.Account.ID)
	}
	if _, err := fx.Store.AccountByBillingCustomerID(fx.Ctx, "stripe", identity.CustomerID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-provider lookup error = %v, want ErrNotFound", err)
	}

	identity.SubscriptionID = "sub_conformance_updated_" + uuid.NewString()
	if err := fx.Store.UpsertBillingIdentity(fx.Ctx, identity); err != nil {
		t.Fatalf("UpsertBillingIdentity(update): %v", err)
	}
	got, err = fx.Store.BillingIdentity(fx.Ctx, fx.Account.ID, "paddle")
	if err != nil || got.SubscriptionID != identity.SubscriptionID {
		t.Fatalf("updated BillingIdentity = (%+v, %v), want subscription=%q", got, err, identity.SubscriptionID)
	}
}

func testInvoiceRefunds(t *testing.T, fx *Fixture) {
	providerInvoiceID := "order-conformance-" + uuid.NewString()
	providerChargeID := "charge-conformance-" + uuid.NewString()
	now := time.Now().UTC().Truncate(time.Second)
	if err := fx.Store.UpsertInvoice(fx.Ctx, state.Invoice{
		AccountID:         fx.Account.ID,
		Provider:          "polar",
		ProviderInvoiceID: providerInvoiceID,
		ProviderChargeID:  providerChargeID,
		Status:            "paid",
		PeriodStart:       now.Add(-time.Hour),
		PeriodEnd:         now,
		TotalCents:        1000,
		AmountPaidCents:   1000,
		Plan:              api.PlanPro,
		Currency:          api.BillingCurrencyLower,
	}); err != nil {
		t.Fatalf("UpsertInvoice: %v", err)
	}
	inv, err := fx.Store.GetInvoiceByProviderID(fx.Ctx, fx.Account.ID, "polar", providerChargeID)
	if err != nil {
		t.Fatalf("GetInvoiceByProviderID: %v", err)
	}
	if inv.ProviderInvoiceID != providerInvoiceID || inv.Plan != api.PlanPro || inv.AmountPaidCents != 1000 {
		t.Fatalf("invoice projection = %+v", inv)
	}
	refund := state.InvoiceRefund{
		InvoiceID:        inv.ID,
		ProviderRefundID: "refund-conformance-" + uuid.NewString(),
		IdempotencyKey:   "refund-key-" + uuid.NewString(),
		AmountCents:      250,
		Source:           "credit",
		Status:           "succeeded",
	}
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, refund); err != nil {
		t.Fatalf("RecordInvoiceRefund: %v", err)
	}
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, refund); err != nil {
		t.Fatalf("RecordInvoiceRefund(replay): %v", err)
	}
	inv, err = fx.Store.GetInvoiceByProviderID(fx.Ctx, fx.Account.ID, "polar", providerInvoiceID)
	if err != nil {
		t.Fatalf("GetInvoiceByProviderID(updated): %v", err)
	}
	if inv.AmountRefundedCents != 250 || inv.CreditsAppliedCents != 250 {
		t.Fatalf("refund totals = refunded=%d credits=%d, want 250/250", inv.AmountRefundedCents, inv.CreditsAppliedCents)
	}
	refund.ProviderRefundID = "refund-excess-" + uuid.NewString()
	refund.IdempotencyKey = "refund-excess-key-" + uuid.NewString()
	refund.AmountCents = 751
	refund.Source = "operator"
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, refund); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("excess refund error = %v, want ErrConflict", err)
	}

	pending := state.InvoiceRefund{
		InvoiceID: inv.ID, ProviderRefundID: "refund-pending-" + uuid.NewString(),
		IdempotencyKey: "refund-pending-key-" + uuid.NewString(),
		AmountCents:    100, Source: "operator", Status: "pending",
	}
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, pending); err != nil {
		t.Fatalf("RecordInvoiceRefund(pending): %v", err)
	}
	inv, err = fx.Store.GetInvoiceByID(fx.Ctx, inv.ID)
	if err != nil || inv.AmountRefundedCents != 250 || inv.AmountRefundPendingCents != 100 {
		t.Fatalf("pending totals = (%+v, %v), want settled=250 pending=100", inv, err)
	}
	pending.IdempotencyKey = "webhook-" + pending.ProviderRefundID
	pending.Source = "webhook"
	pending.Status = "succeeded"
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, pending); err != nil {
		t.Fatalf("RecordInvoiceRefund(pending->succeeded): %v", err)
	}
	inv, err = fx.Store.GetInvoiceByID(fx.Ctx, inv.ID)
	if err != nil || inv.AmountRefundedCents != 350 || inv.AmountRefundPendingCents != 0 {
		t.Fatalf("settled totals = (%+v, %v), want settled=350 pending=0", inv, err)
	}

	failed := state.InvoiceRefund{
		InvoiceID: inv.ID, ProviderRefundID: "refund-failed-" + uuid.NewString(),
		IdempotencyKey: "refund-failed-key-" + uuid.NewString(),
		AmountCents:    50, Source: "operator", Status: "pending",
	}
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, failed); err != nil {
		t.Fatalf("RecordInvoiceRefund(failed pending): %v", err)
	}
	failed.Status = "failed"
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, failed); err != nil {
		t.Fatalf("RecordInvoiceRefund(pending->failed): %v", err)
	}
	inv, err = fx.Store.GetInvoiceByID(fx.Ctx, inv.ID)
	if err != nil || inv.AmountRefundedCents != 350 || inv.AmountRefundPendingCents != 0 {
		t.Fatalf("failed totals = (%+v, %v), want settled=350 pending=0", inv, err)
	}

	// A provider can fail a refund after reporting it succeeded: the settled
	// amount is reversed, and a stale success afterwards does not restore it
	// (implicit state machines audit 2026-11-08, finding 5).
	returned := state.InvoiceRefund{
		InvoiceID: inv.ID, ProviderRefundID: "refund-returned-" + uuid.NewString(),
		IdempotencyKey: "refund-returned-key-" + uuid.NewString(),
		AmountCents:    100, Source: "operator", Status: "succeeded",
	}
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, returned); err != nil {
		t.Fatalf("RecordInvoiceRefund(settled): %v", err)
	}
	for _, status := range []string{"failed", "succeeded"} {
		returned.Status = status
		if err := fx.Store.RecordInvoiceRefund(fx.Ctx, returned); err != nil {
			t.Fatalf("RecordInvoiceRefund(settled->%s): %v", status, err)
		}
		inv, err = fx.Store.GetInvoiceByID(fx.Ctx, inv.ID)
		if err != nil || inv.AmountRefundedCents != 350 || inv.AmountRefundPendingCents != 0 {
			t.Fatalf("after settled->%s totals = (%+v, %v), want settled=350 pending=0", status, inv, err)
		}
	}

	credit, err := fx.Store.CreateAccountCredit(fx.Ctx, state.AccountCredit{
		AccountID: fx.Account.ID, CentsRemaining: 100, Reason: "async refund",
	})
	if err != nil {
		t.Fatalf("CreateAccountCredit(async refund): %v", err)
	}
	consumed, err := fx.Store.ConsumeAccountCredit(fx.Ctx, state.ConsumeAccountCreditParams{
		AccountID: fx.Account.ID, TargetCents: 100, Provider: "polar",
		ProviderInvoiceID: providerInvoiceID, InvoiceID: inv.ID,
		Reason: "async refund", Actor: "apid",
	})
	if err != nil || consumed.ConsumedCents != 100 {
		t.Fatalf("ConsumeAccountCredit(async refund) = (%+v, %v)", consumed, err)
	}
	creditRefund := state.InvoiceRefund{
		InvoiceID: inv.ID, ProviderRefundID: "refund-credit-failed-" + uuid.NewString(),
		IdempotencyKey: "refund-credit-failed-key-" + uuid.NewString(),
		AmountCents:    100, Source: "credit", Status: "pending",
	}
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, creditRefund); err != nil {
		t.Fatalf("RecordInvoiceRefund(credit pending): %v", err)
	}
	creditRefund.Status = "failed"
	if err := fx.Store.RecordInvoiceRefund(fx.Ctx, creditRefund); err != nil {
		t.Fatalf("RecordInvoiceRefund(credit failed): %v", err)
	}
	active, err := fx.Store.ListActiveCreditsForConsumption(fx.Ctx, fx.Account.ID)
	if err != nil || len(active) != 1 || active[0].ID != credit.ID || active[0].CentsRemaining != 100 {
		t.Fatalf("restored credits = (%+v, %v), want %s with 100 cents", active, err, credit.ID)
	}
	replay, err := fx.Store.ConsumeAccountCredit(fx.Ctx, state.ConsumeAccountCreditParams{
		AccountID: fx.Account.ID, TargetCents: 100, Provider: "polar",
		ProviderInvoiceID: providerInvoiceID, InvoiceID: inv.ID,
		Reason: "async refund replay", Actor: "apid",
	})
	if err != nil || !replay.AlreadyConsumedForInvoice || replay.ConsumedCents != 0 {
		t.Fatalf("replayed reversed consumption = (%+v, %v), want idempotent zero", replay, err)
	}
}

func testInvoiceHistoryImport(t *testing.T, fx *Fixture) {
	now := time.Now().UTC().Truncate(time.Second)
	inv := state.Invoice{
		AccountID: fx.Account.ID, Provider: "stripe",
		ProviderInvoiceID: "history-" + uuid.NewString(),
		ProviderChargeID:  "charge-history-" + uuid.NewString(),
		Number:            "HISTORY-001", Status: "paid",
		PeriodStart: now.Add(-30 * 24 * time.Hour), PeriodEnd: now,
		SubtotalCents: 900, TaxCents: 100, TotalCents: 1000, AmountPaidCents: 1000,
		Plan: state.InvoicePlanUnknown, Currency: api.BillingCurrencyLower, PDFAvailable: true,
		Details: &state.InvoiceDetails{PaymentTerms: "Net 30"},
	}

	inserted, err := fx.Store.ImportInvoiceHistory(fx.Ctx, fx.Account.ID, "stripe", []state.Invoice{inv, inv})
	if err != nil || inserted != 1 {
		t.Fatalf("ImportInvoiceHistory(page) = (%d, %v), want one insert", inserted, err)
	}
	stored, err := fx.Store.GetInvoiceByProviderID(fx.Ctx, fx.Account.ID, "stripe", inv.ProviderInvoiceID)
	if err != nil || stored.Plan != state.InvoicePlanUnknown || stored.TotalCents != 1000 ||
		stored.Details == nil || stored.Details.PaymentTerms != "Net 30" || stored.Lifecycle == nil {
		t.Fatalf("imported invoice = (%+v, %v), want unknown-plan invoice with details and lifecycle", stored, err)
	}

	// Replaying history must never replace newer webhook/provider state.
	replay := inv
	replay.Number, replay.TotalCents, replay.AmountPaidCents = "HISTORY-CHANGED", 1200, 1200
	inserted, err = fx.Store.ImportInvoiceHistory(fx.Ctx, fx.Account.ID, "stripe", []state.Invoice{replay})
	if err != nil || inserted != 0 {
		t.Fatalf("ImportInvoiceHistory(replay) = (%d, %v), want no insert", inserted, err)
	}
	stored, err = fx.Store.GetInvoiceByProviderID(fx.Ctx, fx.Account.ID, "stripe", inv.ProviderInvoiceID)
	if err != nil || stored.Number != "HISTORY-001" || stored.TotalCents != 1000 {
		t.Fatalf("history replay changed existing invoice: (%+v, %v)", stored, err)
	}

	// Validate the whole page before inserting any of it.
	newInvoice := inv
	newInvoice.ProviderInvoiceID = "history-atomic-" + uuid.NewString()
	invalidInvoice := newInvoice
	invalidInvoice.Provider = "paddle"
	if _, err := fx.Store.ImportInvoiceHistory(fx.Ctx, fx.Account.ID, "stripe", []state.Invoice{newInvoice, invalidInvoice}); err == nil {
		t.Fatal("ImportInvoiceHistory accepted a mixed-provider page")
	}
	if _, err := fx.Store.GetInvoiceByProviderID(fx.Ctx, fx.Account.ID, "stripe", newInvoice.ProviderInvoiceID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("invalid page partially inserted an invoice: %v", err)
	}
}

func testInvoiceDetailRefresh(t *testing.T, fx *Fixture) {
	now := time.Now().UTC().Truncate(time.Second)
	inv := state.Invoice{
		AccountID: fx.Account.ID, Provider: "polar",
		ProviderInvoiceID: "refresh-" + uuid.NewString(),
		Status:            "paid", PeriodStart: now.Add(-30 * 24 * time.Hour), PeriodEnd: now,
		SubtotalCents: 1000, TotalCents: 1000, AmountPaidCents: 1000,
		Plan: api.PlanPro, Currency: api.BillingCurrencyLower,
	}
	if err := fx.Store.UpsertInvoice(fx.Ctx, inv); err != nil {
		t.Fatalf("UpsertInvoice: %v", err)
	}
	stored, err := fx.Store.GetInvoiceByProviderID(fx.Ctx, fx.Account.ID, inv.Provider, inv.ProviderInvoiceID)
	if err != nil {
		t.Fatalf("GetInvoiceByProviderID: %v", err)
	}
	details := &state.InvoiceDetails{
		IssuerName: "Gregale", PaymentTerms: "Net 30",
		Lines: &state.InvoiceLines{Complete: true, Items: []state.InvoiceLineItem{{
			ID: "plan-line", Description: "Managed service", ChargeCategory: "Purchase", NetCents: 1000,
		}}},
	}
	refreshed, err := fx.Store.RefreshInvoiceDetails(fx.Ctx, fx.Account.ID, stored.ID, stored.UpdatedAt, details)
	if err != nil || refreshed.Details == nil || refreshed.Details.PaymentTerms != "Net 30" ||
		refreshed.Details.Lines == nil || refreshed.TotalCents != stored.TotalCents ||
		refreshed.AmountPaidCents != stored.AmountPaidCents || refreshed.ProviderInvoiceID != stored.ProviderInvoiceID {
		t.Fatalf("RefreshInvoiceDetails = (%+v, %v), want richer details without financial changes", refreshed, err)
	}
	if _, err := fx.Store.RefreshInvoiceDetails(fx.Ctx, fx.Account.ID, stored.ID, stored.UpdatedAt, details); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale RefreshInvoiceDetails error = %v, want ErrConflict", err)
	}
}

// Billing review R8-2: a network observation that excludes internal egress
// adds only public bytes, excludes each internal reading once, never goes
// below zero, and carries what a minute could not absorb to the next one.
func testInternalEgressSubtraction(t *testing.T, fx *Fixture) {
	observer, ok := fx.Store.(state.InternalEgressObserver)
	if !ok {
		t.Skip("store does not implement state.InternalEgressObserver")
	}
	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 128, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	minute := time.Now().UTC().Truncate(time.Hour).Add(-50 * time.Minute)
	next := minute.Add(time.Minute)
	before := monthlyNetTx(t, fx, minute)
	for _, at := range []time.Time{minute, next} {
		if err := fx.Store.AppendUsage(fx.Ctx, fx.Account.ID, fx.App.ID, instance.ID, at, 1, 0, 0, 0, 0, 0, 0, 0); err != nil {
			t.Fatalf("AppendUsage: %v", err)
		}
	}
	steps := []struct {
		at                   time.Time
		netTx, internal      int64
		wantBilled, wantExcl int64
	}{
		{minute, 1000, 400, 600, 400}, // first readings: all of both
		{minute, 1000, 400, 0, 0},     // replay after commit: nothing twice
		{minute, 1600, 1500, 0, 600},  // +600 veth, +1100 internal: 500 carries
		{next, 3000, 100, 800, 600},   // +1400 veth; reset 100 plus the 500 carried
	}
	for i, step := range steps {
		billed, _, excluded, err := observer.AppendNetworkUsageObservationExcludingInternal(fx.Ctx,
			fx.Account.ID, fx.App.ID, instance.ID, step.at, step.netTx, true, 0, true, step.internal)
		if err != nil || billed != step.wantBilled || excluded != step.wantExcl {
			t.Fatalf("step %d = (billed %d, excluded %d, %v), want (%d, %d)", i, billed, excluded, err, step.wantBilled, step.wantExcl)
		}
	}
	// 3000 veth bytes less 1600 internal.
	if got := monthlyNetTx(t, fx, minute) - before; got != 1400 {
		t.Fatalf("monthly net_tx_bytes grew by %d, want the 1400 public bytes", got)
	}
}

// Billing review R12-3: an instance already metered before the switch turned
// on had its internal bytes billed by earlier observations. The first
// internal reading only sets the baseline; later ones subtract.
func testInternalEgressBaselineMidway(t *testing.T, fx *Fixture) {
	observer, ok := fx.Store.(state.InternalEgressObserver)
	if !ok {
		t.Skip("store does not implement state.InternalEgressObserver")
	}
	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 128, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	minute := time.Now().UTC().Truncate(time.Hour).Add(-40 * time.Minute)
	if err := fx.Store.AppendUsage(fx.Ctx, fx.Account.ID, fx.App.ID, instance.ID, minute, 1, 0, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatalf("AppendUsage: %v", err)
	}
	if billed, _, err := fx.Store.AppendNetworkUsageObservation(fx.Ctx, fx.Account.ID, fx.App.ID, instance.ID, minute, 10_000, true, 0, true); err != nil || billed != 10_000 {
		t.Fatalf("switch-off observation = (%d, %v), want 10000", billed, err)
	}
	steps := []struct {
		netTx, internal      int64
		wantBilled, wantExcl int64
	}{
		{12_000, 8_000, 2_000, 0}, // first internal reading: baseline only
		{13_000, 8_300, 700, 300}, // +1000 veth, +300 internal
	}
	for i, step := range steps {
		billed, _, excluded, err := observer.AppendNetworkUsageObservationExcludingInternal(fx.Ctx,
			fx.Account.ID, fx.App.ID, instance.ID, minute, step.netTx, true, 0, true, step.internal)
		if err != nil || billed != step.wantBilled || excluded != step.wantExcl {
			t.Fatalf("step %d = (billed %d, excluded %d, %v), want (%d, %d)", i, billed, excluded, err, step.wantBilled, step.wantExcl)
		}
	}
}

func monthlyNetTx(t *testing.T, fx *Fixture, month time.Time) int64 {
	t.Helper()
	rows, err := fx.Store.UsageByMonth(fx.Ctx, fx.Account.ID, month)
	if err != nil {
		t.Fatalf("UsageByMonth: %v", err)
	}
	var total int64
	for _, row := range rows {
		if row.AppID == fx.App.ID {
			total += row.NetTxBytes
		}
	}
	return total
}

func testBillingUsageDelivery(t *testing.T, fx *Fixture) {
	hour := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	const mbSeconds = int64(321)
	const egressBytes = int64(654)
	for _, provider := range []string{"paddle", "polar"} {
		if err := fx.Store.UpsertBillingIdentity(fx.Ctx, state.BillingIdentity{
			AccountID: fx.Account.ID, Provider: provider,
			CustomerID:  provider + "-usage-" + uuid.NewString(),
			BillingFrom: hour,
		}); err != nil {
			t.Fatalf("UpsertBillingIdentity(%s): %v", provider, err)
		}
	}
	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 128, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	usageMinute := hour.Add(5 * time.Minute)
	if err := fx.Store.AppendUsage(fx.Ctx, fx.Account.ID, fx.App.ID, instance.ID, usageMinute, mbSeconds, 0, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatalf("AppendUsage: %v", err)
	}
	txDelta, rxDelta, err := fx.Store.AppendNetworkUsageObservation(fx.Ctx, fx.Account.ID, fx.App.ID, instance.ID, usageMinute, egressBytes, true, 17, true)
	if err != nil || txDelta != egressBytes || rxDelta != 17 {
		t.Fatalf("AppendNetworkUsageObservation = (%d, %d, %v), want (%d, 17, nil)", txDelta, rxDelta, err, egressBytes)
	}
	txDelta, rxDelta, err = fx.Store.AppendNetworkUsageObservation(fx.Ctx, fx.Account.ID, fx.App.ID, instance.ID, usageMinute, egressBytes, true, 17, true)
	if err != nil || txDelta != 0 || rxDelta != 0 {
		t.Fatalf("AppendNetworkUsageObservation(replay) = (%d, %d, %v), want zero delta", txDelta, rxDelta, err)
	}
	pending, err := fx.Store.PendingBillingUsageWindows(fx.Ctx, "paddle", hour, hour.Add(time.Hour))
	if err != nil || len(pending) != 1 || pending[0].AccountID != fx.Account.ID || !pending[0].Hour.Equal(hour) || pending[0].MBSeconds != mbSeconds {
		t.Fatalf("PendingBillingUsageWindows = (%+v, %v), want one %d-MB-second window", pending, err, mbSeconds)
	}
	if err := fx.Store.RecordBillingUsageDelivery(fx.Ctx, "paddle", fx.Account.ID, hour, mbSeconds); err != nil {
		t.Fatalf("RecordBillingUsageDelivery: %v", err)
	}
	pending, err = fx.Store.PendingBillingUsageWindows(fx.Ctx, "paddle", hour, hour.Add(time.Hour))
	if err != nil || len(pending) != 0 {
		t.Fatalf("paddle pending after delivery = (%+v, %v), want empty", pending, err)
	}
	// A compute receipt for the hour must not suppress its independently
	// delivered egress meter.
	meterPending, err := fx.Store.PendingBillingMeterUsageWindows(fx.Ctx, "paddle", state.BillingMeterEgress, hour, hour.Add(time.Hour))
	if err != nil || len(meterPending) != 1 || meterPending[0].Quantity != egressBytes || meterPending[0].Meter != state.BillingMeterEgress {
		t.Fatalf("paddle pending egress = (%+v, %v), want one %d-byte window", meterPending, err, egressBytes)
	}
	if err := fx.Store.RecordBillingMeterUsageDelivery(fx.Ctx, "paddle", fx.Account.ID, state.BillingMeterEgress, hour, egressBytes); err != nil {
		t.Fatalf("RecordBillingMeterUsageDelivery(egress): %v", err)
	}
	meterPending, err = fx.Store.PendingBillingMeterUsageWindows(fx.Ctx, "paddle", state.BillingMeterEgress, hour, hour.Add(time.Hour))
	if err != nil || len(meterPending) != 0 {
		t.Fatalf("paddle pending egress after delivery = (%+v, %v), want empty", meterPending, err)
	}
	pending, err = fx.Store.PendingBillingUsageWindows(fx.Ctx, "polar", hour, hour.Add(time.Hour))
	if err != nil || len(pending) != 1 || pending[0].AccountID != fx.Account.ID || !pending[0].Hour.Equal(hour) || pending[0].MBSeconds != mbSeconds {
		t.Fatalf("polar pending after paddle delivery = (%+v, %v), want original window", pending, err)
	}
}

func testPaddleOverageWindowExistence(t *testing.T, fx *Fixture) {
	window := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	exists, err := fx.Store.PaddleOverageWindowExists(fx.Ctx, fx.Account.ID, window)
	if err != nil || exists {
		t.Fatalf("PaddleOverageWindowExists(fresh) = (%v, %v), want false", exists, err)
	}
	claimed, err := fx.Store.ClaimPaddleOverageWindow(fx.Ctx, fx.Account.ID, window, "conformance", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimPaddleOverageWindow = (%v, %v), want true", claimed, err)
	}
	exists, err = fx.Store.PaddleOverageWindowExists(fx.Ctx, fx.Account.ID, window)
	if err != nil || !exists {
		t.Fatalf("PaddleOverageWindowExists(pending) = (%v, %v), want true", exists, err)
	}
	if err := fx.Store.CompletePaddleOverageWindow(fx.Ctx, fx.Account.ID, window, 321); err != nil {
		t.Fatalf("CompletePaddleOverageWindow: %v", err)
	}
	exists, err = fx.Store.PaddleOverageWindowExists(fx.Ctx, fx.Account.ID, window)
	if err != nil || !exists {
		t.Fatalf("PaddleOverageWindowExists(completed) = (%v, %v), want true", exists, err)
	}
}

func testWorkflowAdmissionRecoveryAndCancel(t *testing.T, fx *Fixture) {
	run := &state.WorkflowRun{
		AppID: fx.App.ID, WorkflowName: "conformance", Status: state.WorkflowRunStatusRunning,
		Input: []byte(`{"input":true}`), DefinitionSnapshot: []byte(`{"steps":["first","second"]}`),
	}
	active, err := fx.Store.CreateWorkflowRunAdmitted(fx.Ctx, run, 1, 0)
	if err != nil || active != 1 {
		t.Fatalf("CreateWorkflowRunAdmitted = (%d, %v), want (1, nil)", active, err)
	}
	overQuota := &state.WorkflowRun{
		AppID: fx.App.ID, WorkflowName: "over-quota",
		Input: []byte(`{}`), DefinitionSnapshot: []byte(`{"steps":[]}`),
	}
	active, err = fx.Store.CreateWorkflowRunAdmitted(fx.Ctx, overQuota, 1, 0)
	if !errors.Is(err, state.ErrWorkflowRunQuotaExceeded) || active != 1 {
		t.Fatalf("CreateWorkflowRunAdmitted(over quota) = (%d, %v), want (1, ErrWorkflowRunQuotaExceeded)", active, err)
	}

	if err := fx.Store.CreateWorkflowSteps(fx.Ctx, run.ID, []*state.WorkflowStep{
		{StepName: "first", Status: state.WorkflowStepStatusRunning, Attempt: 2},
		{StepName: "second", Status: state.WorkflowStepStatusPending},
	}); err != nil {
		t.Fatalf("CreateWorkflowSteps: %v", err)
	}
	if err := fx.Store.RecoverWorkflowRun(fx.Ctx, run.ID); err != nil {
		t.Fatalf("RecoverWorkflowRun: %v", err)
	}
	recovered, err := fx.Store.GetWorkflowRun(fx.Ctx, run.ID)
	if err != nil || recovered.Status != state.WorkflowRunStatusPending {
		t.Fatalf("GetWorkflowRun(recovered) = (%#v, %v), want pending", recovered, err)
	}
	steps, err := fx.Store.GetWorkflowSteps(fx.Ctx, run.ID)
	if err != nil || len(steps) != 2 || steps[0].Status != state.WorkflowStepStatusPending || steps[0].Attempt != 2 {
		t.Fatalf("GetWorkflowSteps(recovered) = (%#v, %v), want first pending at preserved attempt 2", steps, err)
	}

	// production-us hunt #5 (H5-45): cancelling while a step's handler runs
	// must close that step's attempt, not leave it running forever.
	if _, err := fx.Store.StartWorkflowStep(fx.Ctx, run.ID, "first", 3, []byte(`{}`)); err != nil {
		t.Fatalf("StartWorkflowStep: %v", err)
	}
	const reason = "cancelled by conformance"
	cancelled, err := fx.Store.CancelWorkflowRun(fx.Ctx, run.ID, reason)
	if err != nil || cancelled.Status != state.WorkflowRunStatusFailed || cancelled.LastError == nil || *cancelled.LastError != reason || cancelled.FinishedAt == nil {
		t.Fatalf("CancelWorkflowRun = (%#v, %v), want terminal failure with reason", cancelled, err)
	}
	steps, err = fx.Store.GetWorkflowSteps(fx.Ctx, run.ID)
	if err != nil || len(steps) != 2 || steps[0].Status != state.WorkflowStepStatusSkipped || steps[1].Status != state.WorkflowStepStatusSkipped {
		t.Fatalf("GetWorkflowSteps(cancelled) = (%#v, %v), want both skipped", steps, err)
	}
	attempts, err := fx.Store.GetWorkflowStepAttempts(fx.Ctx, run.ID, "first")
	if err != nil || len(attempts) != 1 || attempts[0].Status != state.WorkflowAttemptStatusFailed || attempts[0].FinishedAt == nil {
		t.Fatalf("GetWorkflowStepAttempts(cancelled) = (%+v, %v), want the in-flight attempt failed and finished", attempts, err)
	}
	unchanged, err := fx.Store.CancelWorkflowRun(fx.Ctx, run.ID, "replacement reason")
	if err != nil || unchanged.LastError == nil || *unchanged.LastError != reason {
		t.Fatalf("CancelWorkflowRun(terminal) = (%#v, %v), want original terminal result", unchanged, err)
	}
}

func testWorkflowConcurrencyLimitQueues(t *testing.T, fx *Fixture) {
	definition := json.RawMessage(`{"name":"limited","max_concurrent_runs":1,"steps":[{"name":"work","run":"handler"}]}`)
	base := time.Now().UTC().Add(-time.Minute)
	first := &state.WorkflowRun{AppID: fx.App.ID, WorkflowName: "limited", Status: state.WorkflowRunStatusPending,
		DefinitionSnapshot: definition, ScheduledFor: base}
	second := &state.WorkflowRun{AppID: fx.App.ID, WorkflowName: "limited", Status: state.WorkflowRunStatusPending,
		DefinitionSnapshot: definition, ScheduledFor: base.Add(time.Second)}
	for _, run := range []*state.WorkflowRun{first, second} {
		if err := fx.Store.CreateWorkflowRun(fx.Ctx, run); err != nil {
			t.Fatalf("CreateWorkflowRun(%s): %v", run.WorkflowName, err)
		}
	}

	type claimResult struct {
		run *state.WorkflowRun
		err error
	}
	start := make(chan struct{})
	results := make(chan claimResult, 2)
	for range 2 {
		go func() {
			<-start
			run, err := fx.Store.ClaimNextDueWorkflowRun(fx.Ctx)
			results <- claimResult{run: run, err: err}
		}()
	}
	close(start)
	var claimed *state.WorkflowRun
	for range 2 {
		result := <-results
		if result.err == nil {
			if claimed != nil {
				t.Fatalf("concurrent claims started both runs at max_concurrent_runs=1: %s and %s", claimed.ID, result.run.ID)
			}
			claimed = result.run
		} else if !errors.Is(result.err, state.ErrNotFound) {
			t.Fatalf("concurrent claim error = %v, want ErrNotFound for the queued run", result.err)
		}
	}
	if claimed == nil || claimed.Status != state.WorkflowRunStatusRunning {
		t.Fatalf("concurrent claims produced no running slot: %+v", claimed)
	}
	queuedID := first.ID
	if claimed.ID == first.ID {
		queuedID = second.ID
	}
	if err := fx.Store.MarkWorkflowRunStatus(fx.Ctx, claimed.ID, state.WorkflowRunStatusSucceeded, nil, nil); err != nil {
		t.Fatalf("finish running slot: %v", err)
	}
	queued, err := fx.Store.ClaimNextDueWorkflowRun(fx.Ctx)
	if err != nil || queued.ID != queuedID || queued.Status != state.WorkflowRunStatusRunning {
		t.Fatalf("queued run after slot release = (%+v, %v), want run %s running", queued, err, queuedID)
	}
}

func testWorkflowRunCreateIdempotency(t *testing.T, fx *Fixture) {
	key := "conformance-" + uuid.NewString()
	fingerprint := []byte("01234567890123456789012345678901")
	type result struct {
		run      *state.WorkflowRun
		active   int
		replayed bool
		err      error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			run := &state.WorkflowRun{
				AppID: fx.App.ID, WorkflowName: "idempotent-create", Status: state.WorkflowRunStatusPending,
				Input: json.RawMessage(`{"order_id":"same"}`), DefinitionSnapshot: json.RawMessage(`{"name":"idempotent-create","steps":[]}`),
			}
			active, replayed, err := fx.Store.CreateWorkflowRunAdmittedWithIdempotencyKey(fx.Ctx, run, 1, 0, key, fingerprint)
			results <- result{run: run, active: active, replayed: replayed, err: err}
		}()
	}
	close(start)
	var runID string
	created, replayed := 0, 0
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatalf("CreateWorkflowRunAdmittedWithIdempotencyKey: %v", got.err)
		}
		if runID == "" {
			runID = got.run.ID
		} else if got.run.ID != runID {
			t.Fatalf("concurrent idempotency keys created different runs %s and %s", runID, got.run.ID)
		}
		if got.replayed {
			replayed++
		} else {
			created++
			if got.active != 1 {
				t.Fatalf("first admission active count = %d, want 1", got.active)
			}
		}
	}
	if created != 1 || replayed != 1 {
		t.Fatalf("concurrent create outcomes = created:%d replayed:%d, want one of each", created, replayed)
	}

	lookup, err := fx.Store.GetWorkflowRunByIdempotencyKey(fx.Ctx, fx.App.ID, "idempotent-create", key, fingerprint)
	if err != nil || lookup == nil || lookup.ID != runID || lookup.AppID != fx.App.ID || lookup.WorkflowName != "idempotent-create" {
		t.Fatalf("idempotency lookup = (%+v, %v), want original scoped run %s", lookup, err, runID)
	}
	var input map[string]string
	if err := json.Unmarshal(lookup.Input, &input); err != nil || input["order_id"] != "same" {
		t.Fatalf("idempotency lookup input = (%s, %v), want original input", lookup.Input, err)
	}
	changedFingerprint := append([]byte(nil), fingerprint...)
	changedFingerprint[0] = 'x'
	for _, tc := range []struct {
		name, appID, workflowName, key string
		fingerprint                    []byte
		want                           error
	}{
		{"other app", uuid.NewString(), "idempotent-create", key, fingerprint, state.ErrWorkflowRunNotFound},
		{"other workflow", fx.App.ID, "other-workflow", key, fingerprint, state.ErrWorkflowRunNotFound},
		{"other key", fx.App.ID, "idempotent-create", "other-" + key, fingerprint, state.ErrWorkflowRunNotFound},
		{"changed request", fx.App.ID, "idempotent-create", key, changedFingerprint, state.ErrWorkflowRunIdempotencyConflict},
	} {
		got, err := fx.Store.GetWorkflowRunByIdempotencyKey(fx.Ctx, tc.appID, tc.workflowName, tc.key, tc.fingerprint)
		if !errors.Is(err, tc.want) || got != nil {
			t.Fatalf("idempotency lookup (%s) = (%+v, %v), want nil and %v", tc.name, got, err, tc.want)
		}
	}
	// A caller cannot alter the authoritative input through the returned value.
	lookup.Input[0] = 'x'
	unchanged, err := fx.Store.GetWorkflowRunByIdempotencyKey(fx.Ctx, fx.App.ID, "idempotent-create", key, fingerprint)
	if err != nil || unchanged == nil || !json.Valid(unchanged.Input) {
		t.Fatalf("idempotency lookup returned aliased input = (%+v, %v)", unchanged, err)
	}

	changedDefinition := &state.WorkflowRun{
		AppID: fx.App.ID, WorkflowName: "idempotent-create", Status: state.WorkflowRunStatusPending,
		Input: json.RawMessage(`{"order_id":"same"}`), DefinitionSnapshot: json.RawMessage(`{"name":"new-published-definition","steps":[]}`),
	}
	if _, isReplay, err := fx.Store.CreateWorkflowRunAdmittedWithIdempotencyKey(fx.Ctx, changedDefinition, 1, 0, key, fingerprint); err != nil || !isReplay {
		t.Fatalf("replay after definition update = (replayed:%t, err:%v), want original run", isReplay, err)
	}
	var replayedSnapshot, expectedSnapshot any
	if err := json.Unmarshal(changedDefinition.DefinitionSnapshot, &replayedSnapshot); err != nil {
		t.Fatalf("decode replayed definition snapshot: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"name":"idempotent-create","steps":[]}`), &expectedSnapshot); err != nil {
		t.Fatal(err)
	}
	if changedDefinition.ID != runID || !reflect.DeepEqual(replayedSnapshot, expectedSnapshot) {
		t.Fatalf("definition update changed replayed run = %+v", changedDefinition)
	}

	changedInputFingerprint := append([]byte(nil), fingerprint...)
	changedInputFingerprint[0] = 'x'
	conflict := &state.WorkflowRun{
		AppID: fx.App.ID, WorkflowName: "idempotent-create", Status: state.WorkflowRunStatusPending,
		Input: json.RawMessage(`{"order_id":"different"}`), DefinitionSnapshot: json.RawMessage(`{"name":"idempotent-create","steps":[]}`),
	}
	if _, isReplay, err := fx.Store.CreateWorkflowRunAdmittedWithIdempotencyKey(fx.Ctx, conflict, 1, 0, key, changedInputFingerprint); !errors.Is(err, state.ErrWorkflowRunIdempotencyConflict) || isReplay {
		t.Fatalf("changed-input retry = (replayed:%t, err:%v), want idempotency conflict", isReplay, err)
	}

	other := &state.WorkflowRun{AppID: fx.App.ID, WorkflowName: "idempotent-create", Input: json.RawMessage(`{}`), DefinitionSnapshot: json.RawMessage(`{}`)}
	if _, _, err := fx.Store.CreateWorkflowRunAdmittedWithIdempotencyKey(fx.Ctx, other, 1, 0, "other-"+uuid.NewString(), fingerprint); !errors.Is(err, state.ErrWorkflowRunQuotaExceeded) {
		t.Fatalf("new key after quota consumed = %v, want ErrWorkflowRunQuotaExceeded", err)
	}
}

func testPendingInvocationCancel(t *testing.T, fx *Fixture) {
	pending, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationDelayedTask, DueAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation(pending): %v", err)
	}
	result, err := fx.Store.CancelPendingInvocation(fx.Ctx, pending.ID)
	if err != nil || result != state.InvocationCancelled {
		t.Fatalf("CancelPendingInvocation(pending) = (%q, %v), want cancelled", result, err)
	}

	dispatching, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationDelayedTask, DueAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation(dispatching): %v", err)
	}
	if _, err := fx.Store.ClaimInvocation(fx.Ctx, dispatching.ID, "conformance-instance", 30); err != nil {
		t.Fatalf("ClaimInvocation: %v", err)
	}
	result, err = fx.Store.CancelPendingInvocation(fx.Ctx, dispatching.ID)
	if err != nil || result != state.InvocationDispatching {
		t.Fatalf("CancelPendingInvocation(dispatching) = (%q, %v), want dispatching", result, err)
	}
}

func testDelayedTaskListing(t *testing.T, fx *Fixture) {
	now := time.Now().UTC()
	first, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationDelayedTask, DueAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation(first delayed task): %v", err)
	}
	if _, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationAsyncInvoke, DueAt: now,
	}); err != nil {
		t.Fatalf("EnqueueInvocation(async control): %v", err)
	}
	second, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationDelayedTask, DueAt: now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation(second delayed task): %v", err)
	}

	limits := api.MustLimitsFor(api.PlanPro)
	foreignApp, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID: fx.Account.ID, Slug: "delayed-list-foreign-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: limits.RAMMB,
		MaxConcurrency: limits.MaxConcurrency, IdleTimeoutS: limits.IdleTimeoutS,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota(foreign): %v", err)
	}
	if _, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: foreignApp.ID, AccountID: fx.Account.ID,
		Source: state.InvocationDelayedTask, DueAt: now.Add(3 * time.Minute),
	}); err != nil {
		t.Fatalf("EnqueueInvocation(foreign delayed task): %v", err)
	}

	page, err := fx.Store.ListDelayedTasksForApp(fx.Ctx, fx.App.ID, 1, "")
	if err != nil {
		t.Fatalf("ListDelayedTasksForApp(first page): %v", err)
	}
	if len(page) != 1 || page[0].ID != second.ID {
		t.Fatalf("first delayed-task page = %+v, want newest task %s", page, second.ID)
	}
	next, err := fx.Store.ListDelayedTasksForApp(fx.Ctx, fx.App.ID, 1, page[0].ID)
	if err != nil {
		t.Fatalf("ListDelayedTasksForApp(next page): %v", err)
	}
	if len(next) != 1 || next[0].ID != first.ID {
		t.Fatalf("next delayed-task page = %+v, want older task %s", next, first.ID)
	}
}

func testAsyncInvocationHistory(t *testing.T, fx *Fixture) {
	first, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationAsyncInvoke, DueAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation(first async): %v", err)
	}
	if _, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationQueue, DueAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("EnqueueInvocation(queue control): %v", err)
	}
	second, err := fx.Store.EnqueueInvocation(fx.Ctx, state.Invocation{
		AppID: fx.App.ID, AccountID: fx.Account.ID,
		Source: state.InvocationAsyncInvoke, DueAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("EnqueueInvocation(second async): %v", err)
	}

	page, err := fx.Store.ListAsyncInvocationsForAccount(fx.Ctx, fx.Account.ID, 1, "")
	if err != nil || len(page) != 1 || page[0].Source != state.InvocationAsyncInvoke {
		t.Fatalf("ListAsyncInvocationsForAccount(first page) = (%+v, %v), want one async row", page, err)
	}
	next, err := fx.Store.ListAsyncInvocationsForAccount(fx.Ctx, fx.Account.ID, 1, page[0].ID)
	if err != nil || len(next) != 1 || next[0].Source != state.InvocationAsyncInvoke || next[0].ID == page[0].ID {
		t.Fatalf("ListAsyncInvocationsForAccount(next page) = (%+v, %v), want the other async row", next, err)
	}
	if (page[0].ID != first.ID && page[0].ID != second.ID) || (next[0].ID != first.ID && next[0].ID != second.ID) {
		t.Fatalf("async history pages = %q, %q; created IDs = %q, %q", page[0].ID, next[0].ID, first.ID, second.ID)
	}
	last, err := fx.Store.ListAsyncInvocationsForAccount(fx.Ctx, fx.Account.ID, 1, next[0].ID)
	if err != nil || len(last) != 0 {
		t.Fatalf("ListAsyncInvocationsForAccount(last page) = (%+v, %v), want empty", last, err)
	}
}

func testBetaFirstSuccess(t *testing.T, fx *Fixture) {
	firstInstance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateParked), 128, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance(parked): %v", err)
	}
	secondInstance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 128, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance(running): %v", err)
	}
	firstAt := fx.Account.CreatedAt.Add(10 * time.Second)
	secondAt := fx.Account.CreatedAt.Add(30 * time.Second)
	if _, err := fx.Store.TouchInstancesLastSeen(fx.Ctx, []state.InstanceTouch{
		{InstanceID: secondInstance.ID, LastRequest: secondAt},
		{InstanceID: firstInstance.ID, LastRequest: firstAt},
	}); err != nil {
		t.Fatalf("TouchInstancesLastSeen: %v", err)
	}
	rows, err := fx.Store.ListFirstSuccessfulRequestsForAccountsCreatedSince(
		fx.Ctx, fx.Account.CreatedAt.Add(-time.Second))
	if err != nil {
		t.Fatalf("ListFirstSuccessfulRequestsForAccountsCreatedSince: %v", err)
	}
	if len(rows) != 1 || rows[0].AccountID != fx.Account.ID || !rows[0].At.Equal(firstAt) {
		t.Fatalf("first-success rows = %+v, want account=%s at=%s", rows, fx.Account.ID, firstAt)
	}
	rows, err = fx.Store.ListFirstSuccessfulRequestsForAccountsCreatedSince(
		fx.Ctx, fx.Account.CreatedAt.Add(time.Second))
	if err != nil {
		t.Fatalf("ListFirstSuccessfulRequestsForAccountsCreatedSince(excluded): %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("excluded cohort rows = %+v, want none", rows)
	}
}

func testLatestDeploymentPerApp(t *testing.T, fx *Fixture) {
	stamp := time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC)
	lowID := "40000000-0000-0000-0000-000000000001"
	highID := "40000000-0000-0000-0000-000000000002"
	for _, id := range []string{lowID, highID} {
		if _, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
			ID: id, AppID: fx.App.ID, CreatedAt: stamp,
			Kind: state.DeploymentKindImage, Status: state.DeployFailed,
		}); err != nil {
			t.Fatalf("CreateDeployment(%s): %v", id, err)
		}
	}

	limits := api.MustLimitsFor(api.PlanPro)
	secondApp, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID: fx.Account.ID, Slug: "latest-second-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: limits.RAMMB,
		MaxConcurrency: limits.MaxConcurrency, IdleTimeoutS: limits.IdleTimeoutS,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota(second): %v", err)
	}
	secondDeployment, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: secondApp.ID, CreatedAt: stamp.Add(time.Minute),
		Kind: state.DeploymentKindImage, Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(second): %v", err)
	}

	foreignAccount, err := fx.Store.CreateAccount(fx.Ctx, "latest-foreign-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount(foreign): %v", err)
	}
	foreignApp, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID: foreignAccount.ID, Slug: "latest-foreign-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: limits.RAMMB,
		MaxConcurrency: limits.MaxConcurrency, IdleTimeoutS: limits.IdleTimeoutS,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota(foreign): %v", err)
	}
	if _, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: foreignApp.ID, CreatedAt: stamp.Add(2 * time.Minute),
		Kind: state.DeploymentKindImage, Status: state.DeployPending,
	}); err != nil {
		t.Fatalf("CreateDeployment(foreign): %v", err)
	}

	got, err := fx.Store.ListLatestDeploymentPerApp(fx.Ctx, fx.Account.ID)
	if err != nil {
		t.Fatalf("ListLatestDeploymentPerApp: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("latest map = %d rows, want 2: %+v", len(got), got)
	}
	if got[fx.App.ID].ID != highID {
		t.Errorf("fixture app latest = %q, want tie-break winner %q", got[fx.App.ID].ID, highID)
	}
	if got[secondApp.ID].ID != secondDeployment.ID {
		t.Errorf("second app latest = %q, want %q", got[secondApp.ID].ID, secondDeployment.ID)
	}
	if _, ok := got[foreignApp.ID]; ok {
		t.Error("foreign account deployment leaked into latest map")
	}
}

func testAppsWithLiveDeployment(t *testing.T, fx *Fixture) {
	limits := api.MustLimitsFor(api.PlanPro)
	createApp := func(accountID, prefix string) state.App {
		t.Helper()
		app, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
			AccountID:      accountID,
			Slug:           prefix + uuid.NewString(),
			Type:           state.AppTypeApp,
			RAMMB:          limits.RAMMB,
			MaxConcurrency: limits.MaxConcurrency,
			IdleTimeoutS:   limits.IdleTimeoutS,
		}, limits)
		if err != nil {
			t.Fatalf("CreateAppIfUnderQuota(%s): %v", prefix, err)
		}
		return app
	}

	// This app has a deployment, but it is only pending; it must not be
	// reported as runnable merely because deployment history exists.
	pendingApp := createApp(fx.Account.ID, "live-list-pending-")
	if _, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: pendingApp.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
	}); err != nil {
		t.Fatalf("CreateDeployment(pending): %v", err)
	}

	foreignAccount, err := fx.Store.CreateAccount(
		fx.Ctx, "live-list-foreign-"+uuid.NewString()+"@example.com", api.PlanPro,
	)
	if err != nil {
		t.Fatalf("CreateAccount(foreign): %v", err)
	}
	foreignApp := createApp(foreignAccount.ID, "live-list-foreign-app-")
	foreignDeployment, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: foreignApp.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(foreign): %v", err)
	}
	if err := fx.Store.MarkDeploymentLive(fx.Ctx, foreignDeployment.ID); err != nil {
		t.Fatalf("MarkDeploymentLive(foreign): %v", err)
	}

	got, err := fx.Store.ListAppsWithLiveDeployment(fx.Ctx, fx.Account.ID)
	if err != nil {
		t.Fatalf("ListAppsWithLiveDeployment: %v", err)
	}
	if len(got) != 1 || !got[fx.App.ID] {
		t.Fatalf("ListAppsWithLiveDeployment = %+v, want only live app %s", got, fx.App.ID)
	}
	if got[pendingApp.ID] || got[foreignApp.ID] {
		t.Fatalf("ListAppsWithLiveDeployment leaked non-live or foreign app: %+v", got)
	}
}

func testOperatorDeploymentListing(t *testing.T, fx *Fixture) {
	stamp := time.Date(2032, 3, 4, 5, 6, 7, 0, time.UTC)
	failed, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, CreatedAt: stamp, Kind: state.DeploymentKindImage,
		Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(failed): %v", err)
	}
	// CreateDeployment's PostgreSQL implementation inserts a pending row;
	// transition it through the store API so both backends exercise the same
	// failed-state listing behavior.
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, failed.ID, state.DeployFailed, "builder failed"); err != nil {
		t.Fatalf("UpdateDeploymentStatus(failed): %v", err)
	}
	pending, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, CreatedAt: stamp.Add(time.Minute), Kind: state.DeploymentKindImage,
		Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(pending): %v", err)
	}
	limits := api.MustLimitsFor(api.PlanPro)
	foreignAccount, err := fx.Store.CreateAccount(fx.Ctx, "operator-deployments-foreign-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount(foreign): %v", err)
	}
	foreignApp, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID: foreignAccount.ID, Slug: "operator-deployments-foreign-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: limits.RAMMB, MaxConcurrency: limits.MaxConcurrency,
	}, limits)
	if err != nil {
		t.Fatalf("CreateApp(foreign): %v", err)
	}
	foreign, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: foreignApp.ID, CreatedAt: stamp.Add(2 * time.Minute), Kind: state.DeploymentKindImage,
		Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(foreign): %v", err)
	}

	accountRows, err := fx.Store.ListDeploymentsForOperator(fx.Ctx, state.OperatorDeploymentFilter{
		AccountID: fx.Account.ID,
		Statuses:  []state.DeploymentStatus{state.DeployPending, state.DeployFailed},
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("ListDeploymentsForOperator(account): %v", err)
	}
	if len(accountRows) != 2 || accountRows[0].ID != pending.ID || accountRows[1].ID != failed.ID {
		t.Fatalf("account rows = %+v, want pending then failed for fixture app", accountRows)
	}
	appRows, err := fx.Store.ListDeploymentsForOperator(fx.Ctx, state.OperatorDeploymentFilter{
		AppID: fx.App.ID, Statuses: []state.DeploymentStatus{state.DeployPending}, Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListDeploymentsForOperator(app): %v", err)
	}
	if len(appRows) != 1 || appRows[0].ID != pending.ID {
		t.Fatalf("app rows = %+v, want only pending deployment %s", appRows, pending.ID)
	}
	fleetPage, err := fx.Store.ListDeploymentsForOperator(fx.Ctx, state.OperatorDeploymentFilter{
		Statuses: []state.DeploymentStatus{state.DeployPending}, Limit: 1,
	})
	if err != nil {
		t.Fatalf("ListDeploymentsForOperator(fleet page): %v", err)
	}
	fleetNext, err := fx.Store.ListDeploymentsForOperator(fx.Ctx, state.OperatorDeploymentFilter{
		Statuses: []state.DeploymentStatus{state.DeployPending}, Limit: 1, Offset: 1,
	})
	if err != nil {
		t.Fatalf("ListDeploymentsForOperator(fleet next): %v", err)
	}
	if len(fleetPage) != 1 || len(fleetNext) != 1 || fleetPage[0].ID == fleetNext[0].ID {
		t.Fatalf("bounded fleet pages = (%+v, %+v), want two distinct rows including foreign %s", fleetPage, fleetNext, foreign.ID)
	}
}

func testExecutionIntentLifecycle(t *testing.T, fx *Fixture) {
	request := api.CreateExecutionRequest{
		Runtime: api.ExecutionRuntimeNode22,
		Source:  "export default async function main(input) { return input }",
		Input:   []byte(`{"conformance":true}`),
	}
	resolved, problem := request.Resolve(api.PlanPro)
	if problem != nil {
		t.Fatalf("Resolve: %v", problem)
	}
	base := time.Now().UTC().Add(2 * time.Second)
	params := state.CreateExecutionParams{
		AccountID: fx.Account.ID, Request: resolved,
		SourceBytes: len(request.Source), InputBytes: len(request.Input),
		AdmittedAt: base, DeadlineAt: base.Add(time.Duration(resolved.Limits.TimeoutMS) * time.Millisecond),
		SealedPayload: []byte("sealed-conformance-payload"), PayloadKID: "conformance-key",
	}
	created, err := fx.Store.CreateExecution(fx.Ctx, params)
	if err != nil {
		t.Fatalf("CreateExecution: %v", err)
	}
	read, err := fx.Store.ExecutionByID(fx.Ctx, fx.Account.ID, created.ID)
	if err != nil || read.Status != api.ExecutionStatusQueued || read.Result != nil {
		t.Fatalf("ExecutionByID = %#v, %v", read, err)
	}
	listed, err := fx.Store.ListExecutions(fx.Ctx, fx.Account.ID, 10, 0)
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("ListExecutions = %#v, %v", listed, err)
	}
	queued, err := fx.Store.ListExecutionsByStatus(fx.Ctx, fx.Account.ID, api.ExecutionStatusQueued, 10, 0)
	if err != nil || len(queued) != 1 || queued[0].ID != created.ID {
		t.Fatalf("ListExecutionsByStatus = %#v, %v", queued, err)
	}
	claim, err := fx.Store.ClaimExecution(fx.Ctx, "conformance-schedd", base.Add(10*time.Millisecond), time.Second)
	if err != nil {
		t.Fatalf("ClaimExecution: %v", err)
	}
	if claim.ID != created.ID || string(claim.SealedPayload) != "sealed-conformance-payload" || claim.LeaseToken == nil {
		t.Fatalf("ClaimExecution = %#v", claim)
	}
	if err := fx.Store.RenewExecutionLease(fx.Ctx, created.ID, *claim.LeaseToken, base.Add(20*time.Millisecond), time.Second); err != nil {
		t.Fatalf("RenewExecutionLease: %v", err)
	}
	if _, err := fx.Store.MarkExecutionRunning(fx.Ctx, created.ID, "00000000-0000-4000-8000-000000000000", base.Add(30*time.Millisecond)); !errors.Is(err, state.ErrExecutionLeaseLost) {
		t.Fatalf("MarkExecutionRunning with another lease = %v, want ErrExecutionLeaseLost", err)
	}
	if _, err := fx.Store.MarkExecutionRunningVia(fx.Ctx, created.ID, *claim.LeaseToken, "warm", base.Add(30*time.Millisecond)); !errors.Is(err, state.ErrExecutionInvalid) {
		t.Fatalf("MarkExecutionRunningVia with an unknown start path = %v, want ErrExecutionInvalid", err)
	}
	running, err := fx.Store.MarkExecutionRunningVia(fx.Ctx, created.ID, *claim.LeaseToken, api.ExecutionStartPathTemplate, base.Add(30*time.Millisecond))
	if err != nil || running.StartPath != api.ExecutionStartPathTemplate {
		t.Fatalf("MarkExecutionRunningVia = %#v, %v", running, err)
	}
	cancelRequested, err := fx.Store.RequestExecutionCancellation(fx.Ctx, fx.Account.ID, created.ID, base.Add(40*time.Millisecond))
	if err != nil || cancelRequested.Status != api.ExecutionStatusRunning || cancelRequested.CancelRequested == nil {
		t.Fatalf("RequestExecutionCancellation = %#v, %v", cancelRequested, err)
	}
	completed, err := fx.Store.CompleteExecution(fx.Ctx, state.CompleteExecutionParams{
		ID: created.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusCancelled,
		FinishedAt: base.Add(50 * time.Millisecond),
	})
	if err != nil || completed.Status != api.ExecutionStatusCancelled || completed.FinishedAt == nil || completed.StartPath != api.ExecutionStartPathTemplate {
		t.Fatalf("CompleteExecution = %#v, %v", completed, err)
	}

	expiringRequest := request
	expiringRequest.Limits = &api.ExecutionLimitRequest{TimeoutMS: api.ExecutionTimeoutMinMS}
	expiringResolved, problem := expiringRequest.Resolve(api.PlanPro)
	if problem != nil {
		t.Fatalf("Resolve expiring: %v", problem)
	}
	expiringAt := base.Add(100 * time.Millisecond)
	params.Request = expiringResolved
	params.AdmittedAt = expiringAt
	params.DeadlineAt = expiringAt.Add(time.Duration(expiringResolved.Limits.TimeoutMS) * time.Millisecond)
	params.SealedPayload = []byte("sealed-expiring-payload")
	if _, err := fx.Store.CreateExecution(fx.Ctx, params); err != nil {
		t.Fatalf("CreateExecution(expiring): %v", err)
	}
	sweep, err := fx.Store.SweepExecutions(fx.Ctx, params.DeadlineAt, 10)
	if err != nil {
		t.Fatalf("SweepExecutions: %v", err)
	}
	if sweep.ExpiredQueued != 1 || sweep.PayloadsDeleted != 1 {
		t.Fatalf("SweepExecutions = %#v", sweep)
	}
}

func testPublicStatusLifecycle(t *testing.T, fx *Fixture) {
	startsAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	input := state.StatusEventCreate{
		IdempotencyKey: "status-create-" + uuid.NewString(), Actor: fx.Account.ID,
		Kind: publicstatus.KindIncident, Title: "Conformance incident", Impact: publicstatus.StateDegraded,
		Components: []publicstatus.Component{publicstatus.ComponentAPIConsole}, State: publicstatus.LifecycleInvestigating,
		StartsAt: &startsAt, Message: "Investigating from the shared state contract.",
	}
	created, err := fx.Store.CreatePublicStatusEvent(fx.Ctx, input)
	if err != nil {
		t.Fatalf("CreatePublicStatusEvent: %v", err)
	}
	replayed, err := fx.Store.CreatePublicStatusEvent(fx.Ctx, input)
	if err != nil || replayed.PublicID != created.PublicID {
		t.Fatalf("CreatePublicStatusEvent replay = (%q,%v), want %q", replayed.PublicID, err, created.PublicID)
	}

	updateKey := "status-update-" + uuid.NewString()
	errs := make(chan error, 8)
	for i := 0; i < cap(errs); i++ {
		go func() {
			_, updateErr := fx.Store.AppendPublicStatusUpdate(fx.Ctx, created.PublicID, state.StatusEventUpdateInput{
				IdempotencyKey: updateKey, Actor: fx.Account.ID, State: publicstatus.LifecycleIdentified,
				Message: "The cause has been identified.",
			})
			errs <- updateErr
		}()
	}
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent AppendPublicStatusUpdate: %v", err)
		}
	}

	got, err := fx.Store.StatusEventByPublicID(fx.Ctx, created.PublicID)
	if err != nil {
		t.Fatalf("StatusEventByPublicID: %v", err)
	}
	if got.State != publicstatus.LifecycleIdentified || len(got.Updates) != 2 || got.Updates[0].At.After(got.Updates[1].At) {
		t.Fatalf("status event after retries = %+v, want one chronological update", got)
	}
	listed, err := fx.Store.ListPublicStatusEvents(fx.Ctx, state.StatusEventListOptions{Kind: publicstatus.KindIncident, ActiveOnly: true, Limit: 10})
	if err != nil || len(listed) != 1 || listed[0].PublicID != created.PublicID {
		t.Fatalf("ListPublicStatusEvents = (%+v,%v)", listed, err)
	}

	bucketAt := time.Now().UTC().Truncate(5 * time.Minute)
	if err := fx.Store.RecordStatusBucket(fx.Ctx, state.StatusBucket{Component: publicstatus.ComponentAPIConsole, BucketAt: bucketAt, State: publicstatus.StateOperational, HasTelemetry: true}); err != nil {
		t.Fatalf("RecordStatusBucket: %v", err)
	}
	if err := fx.Store.RecordStatusBucket(fx.Ctx, state.StatusBucket{Component: publicstatus.ComponentAPIConsole, BucketAt: bucketAt.Add(time.Minute), State: publicstatus.StateMajorOutage, HasTelemetry: true}); err != nil {
		t.Fatalf("RecordStatusBucket replay: %v", err)
	}
	buckets, err := fx.Store.ListStatusBuckets(fx.Ctx, bucketAt.Add(-time.Minute), bucketAt.Add(6*time.Minute))
	if err != nil || len(buckets) != 1 || buckets[0].State != publicstatus.StateOperational {
		t.Fatalf("ListStatusBuckets = (%+v,%v), want first bucket retained", buckets, err)
	}

	audits, err := fx.Store.ListEvents(fx.Ctx, fx.Account.ID, 10)
	if err != nil {
		t.Fatalf("ListEvents status audits: %v", err)
	}
	statusAudits := 0
	for _, event := range audits {
		if event.Kind == "status.event.created" || event.Kind == "status.event.updated" {
			statusAudits++
		}
	}
	if statusAudits != 2 {
		t.Fatalf("status audit count = %d, want create and update", statusAudits)
	}
}

func testExportHistoryPagination(t *testing.T, fx *Fixture) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	depIDs := []string{
		"20000000-0000-0000-0000-000000000001",
		"20000000-0000-0000-0000-000000000002",
		"20000000-0000-0000-0000-000000000003",
	}
	for _, id := range depIDs {
		if _, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
			ID: id, AppID: fx.App.ID, CreatedAt: at,
			Kind: state.DeploymentKindImage, Status: state.DeployFailed,
		}); err != nil {
			t.Fatalf("CreateDeployment(%s): %v", id, err)
		}
	}
	depPage, err := fx.Store.ListDeploymentsForAccountPage(fx.Ctx, fx.Account.ID, time.Time{}, "", 2)
	if err != nil {
		t.Fatalf("ListDeploymentsForAccountPage(first): %v", err)
	}
	if len(depPage) != 2 || depPage[0].ID != depIDs[2] || depPage[1].ID != depIDs[1] {
		t.Fatalf("deployment first page = %+v, want ids 3,2", depPage)
	}
	depNext, err := fx.Store.ListDeploymentsForAccountPage(fx.Ctx, fx.Account.ID, depPage[1].CreatedAt, depPage[1].ID, 2)
	if err != nil {
		t.Fatalf("ListDeploymentsForAccountPage(next): %v", err)
	}
	if len(depNext) == 0 || depNext[0].ID != depIDs[0] {
		t.Fatalf("deployment next page = %+v, want id 1 first", depNext)
	}

	gdprIDs := []string{
		"30000000-0000-0000-0000-000000000001",
		"30000000-0000-0000-0000-000000000002",
		"30000000-0000-0000-0000-000000000003",
	}
	for _, id := range gdprIDs {
		if err := fx.Store.AppendGdprRequest(fx.Ctx, state.GdprRequest{
			ID: id, AccountID: fx.Account.ID, AccountEmail: fx.Account.Email,
			Action: state.GdprActionDelete, RequestedAt: at,
		}); err != nil {
			t.Fatalf("AppendGdprRequest(%s): %v", id, err)
		}
	}
	gdprPage, err := fx.Store.ListGdprRequestsForAccountPage(fx.Ctx, fx.Account.ID, time.Time{}, "", 2)
	if err != nil {
		t.Fatalf("ListGdprRequestsForAccountPage(first): %v", err)
	}
	if len(gdprPage) != 2 || gdprPage[0].ID != gdprIDs[2] || gdprPage[1].ID != gdprIDs[1] {
		t.Fatalf("GDPR first page = %+v, want ids 3,2", gdprPage)
	}
	gdprNext, err := fx.Store.ListGdprRequestsForAccountPage(fx.Ctx, fx.Account.ID, gdprPage[1].RequestedAt, gdprPage[1].ID, 2)
	if err != nil {
		t.Fatalf("ListGdprRequestsForAccountPage(next): %v", err)
	}
	if len(gdprNext) != 1 || gdprNext[0].ID != gdprIDs[0] {
		t.Fatalf("GDPR next page = %+v, want id 1", gdprNext)
	}

	for i := 0; i < 3; i++ {
		if err := fx.Store.AppendEvent(fx.Ctx, "conformance", "export.page", &fx.Account.ID, []byte(`{}`)); err != nil {
			t.Fatalf("AppendEvent(%d): %v", i, err)
		}
	}
	eventPage, err := fx.Store.ListEventsPage(fx.Ctx, fx.Account.ID, time.Time{}, 0, 2)
	if err != nil {
		t.Fatalf("ListEventsPage(first): %v", err)
	}
	if len(eventPage) != 2 || eventPage[0].ID <= eventPage[1].ID {
		t.Fatalf("event first page = %+v, want descending ids", eventPage)
	}
	eventNext, err := fx.Store.ListEventsPage(fx.Ctx, fx.Account.ID, eventPage[1].At, eventPage[1].ID, 2)
	if err != nil {
		t.Fatalf("ListEventsPage(next): %v", err)
	}
	if len(eventNext) != 1 || eventNext[0].ID >= eventPage[1].ID {
		t.Fatalf("event next page = %+v, want final lower id", eventNext)
	}
}

// Seed builds a production-shaped fixture through the Store interface.
func Seed(t *testing.T, store state.Store) *Fixture {
	t.Helper()
	ctx := context.Background()
	plan := api.PlanPro
	limits := api.MustLimitsFor(plan)
	acct, err := store.CreateAccount(ctx, "conformance-"+uuid.NewString()+"@example.com", plan)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	app, err := store.CreateAppIfUnderQuota(ctx, state.App{
		AccountID:      acct.ID,
		Slug:           "conformance-" + uuid.NewString(),
		Type:           state.AppTypeApp,
		Runtime:        "node22",
		RAMMB:          limits.RAMMB,
		MaxConcurrency: limits.MaxConcurrency,
		IdleTimeoutS:   limits.IdleTimeoutS,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota: %v", err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{
		AppID:       app.ID,
		Kind:        state.DeploymentKindImage,
		ImageDigest: "sha256:conformance",
		Status:      state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatalf("MarkDeploymentLive: %v", err)
	}
	dep, err = store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		t.Fatalf("DeploymentByID: %v", err)
	}
	node, err := store.CreateComputeNode(ctx, state.ComputeNode{
		Name:               "conformance-" + uuid.NewString(),
		TargetURL:          "unix:///tmp/conformance-vmmd.sock",
		VPCPUs:             2,
		MemMB:              4096,
		MaxConcurrency:     20,
		AdmissionCeilingMB: 4096,
		VCPUBudget:         2,
		Lifecycle:          state.NodeLifecycleActive,
	})
	if err != nil {
		t.Fatalf("CreateComputeNode: %v", err)
	}
	return &Fixture{Store: store, Ctx: ctx, Account: acct, App: app, Deployment: dep, Node: node}
}

// testNodeAdmissionCeiling pins ADR-193: the per-node RAM ceiling
// (invariant §6.2-2) is enforced by the instances INSERT itself, not only by
// schedd's in-memory ledger.
//
// The arithmetic is spelled out rather than derived from the store, because
// the failure this guards against is precisely the two tiers disagreeing
// about what "used" means. Every figure below is absolute:
//
//	ceiling                    1024 MB
//	three 256 MB admits   3 × (256 + 8) =  792 MB used, 232 MB free
//	a fourth 256 MB admit      256 + 8  =  264 MB > 232 MB free  → refused
//	a 224 MB admit             224 + 8  =  232 MB = 232 MB free  → admitted
//	                                       total 1024 MB = ceiling exactly
//
// The boundary case matters: the ledger admits when used+requested <=
// ceiling, so a store that refused an exact fit would strand the last slot
// on every node in the fleet.
func testNodeAdmissionCeiling(t *testing.T, fx *Fixture) {
	const (
		ceilingMB = 1024
		admitMB   = 256
	)
	node, err := fx.Store.CreateComputeNode(fx.Ctx, state.ComputeNode{
		Name:               "ceiling-" + uuid.NewString(),
		TargetURL:          "unix:///tmp/conformance-ceiling.sock",
		VPCPUs:             2,
		MemMB:              2048,
		MaxConcurrency:     20,
		AdmissionCeilingMB: ceilingMB,
		VCPUBudget:         2,
		Lifecycle:          state.NodeLifecycleActive,
	})
	if err != nil {
		t.Fatalf("CreateComputeNode: %v", err)
	}

	for i := 0; i < 3; i++ {
		if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
			string(state.StateRunning), admitMB, node.ID, uuid.NewString()); err != nil {
			t.Fatalf("CreateInstance(fill %d): %v", i, err)
		}
	}
	const wantUsedAfterFill = 3 * (admitMB + api.PerVMOverheadMB) // 792
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, node.ID); err != nil {
		t.Fatalf("ComputeNodeUsedMB: %v", err)
	} else if got != wantUsedAfterFill {
		t.Fatalf("used after fill = %d MB, want %d MB", got, wantUsedAfterFill)
	}

	// 792 + 264 = 1056 > 1024. This is the admission a second schedd would
	// have made against a stale cached headroom read.
	_, err = fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateWaking), admitMB, node.ID, uuid.NewString())
	if !errors.Is(err, state.ErrNodeCapacity) {
		t.Fatalf("over-ceiling CreateInstance err = %v, want state.ErrNodeCapacity", err)
	}
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, node.ID); err != nil {
		t.Fatalf("ComputeNodeUsedMB after refusal: %v", err)
	} else if got != wantUsedAfterFill {
		t.Fatalf("refused admit left %d MB used, want %d MB — the row was not rolled back", got, wantUsedAfterFill)
	}

	// A parked row holds no resident RAM, so the ceiling must not apply to
	// it however large it is. Guarding it would break park/restore.
	if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateParked), 4096, node.ID, uuid.NewString()); err != nil {
		t.Fatalf("CreateInstance(parked, over ceiling): %v", err)
	}
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, node.ID); err != nil {
		t.Fatalf("ComputeNodeUsedMB after park: %v", err)
	} else if got != wantUsedAfterFill {
		t.Fatalf("parked row counted as %d MB used, want %d MB", got, wantUsedAfterFill)
	}

	// Exact fit: 792 + 232 = 1024 = ceiling.
	const exactFitMB = ceilingMB - wantUsedAfterFill - api.PerVMOverheadMB // 224
	if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateWaking), exactFitMB, node.ID, uuid.NewString()); err != nil {
		t.Fatalf("exact-fit CreateInstance(%d MB): %v", exactFitMB, err)
	}
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, node.ID); err != nil {
		t.Fatalf("ComputeNodeUsedMB after exact fit: %v", err)
	} else if got != ceilingMB {
		t.Fatalf("used after exact fit = %d MB, want %d MB", got, ceilingMB)
	}

	// The fixture's own node is untouched by any of the above, so a
	// full node never blocks admission elsewhere in the fleet.
	if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateWaking), admitMB, fx.Node.ID, uuid.NewString()); err != nil {
		t.Fatalf("CreateInstance on a different node: %v", err)
	}
}

// testNodeAdmissionCeilingOnMigration pins the ownership-transfer half of
// ADR-193.
//
// The INSERT guard covers the door instances come in through. Live migration
// uses a different one: MigrateInstanceOwner moves an existing row by changing
// node_id, so it bypassed the guard entirely and could push a destination past
// its ceiling — the same §6.2-2 violation, through the path the original fix
// did not cover.
//
// The transfer is a real gain for the destination, not a no-op: the row sits in
// 'migrating' while the handoff runs, which the per-node sum excludes, and lands
// in 'running', which it includes.
func testNodeAdmissionCeilingOnMigration(t *testing.T, fx *Fixture) {
	const (
		ceilingMB = 1024
		admitMB   = 248
	)
	mkNode := func(name string) state.ComputeNode {
		t.Helper()
		n, err := fx.Store.CreateComputeNode(fx.Ctx, state.ComputeNode{
			Name: name + "-" + uuid.NewString(), TargetURL: "unix:///tmp/mig.sock",
			VPCPUs: 4, MemMB: 2048, MaxConcurrency: 20,
			AdmissionCeilingMB: ceilingMB, VCPUBudget: 4,
			Lifecycle: state.NodeLifecycleActive,
		})
		if err != nil {
			t.Fatalf("CreateComputeNode(%s): %v", name, err)
		}
		return n
	}
	src, dst := mkNode("mig-src"), mkNode("mig-dst")

	// Fill the destination to exactly its ceiling: 4 x (248 + 8) = 1024.
	for i := 0; i < 4; i++ {
		if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
			string(state.StateRunning), admitMB, dst.ID, uuid.NewString()); err != nil {
			t.Fatalf("fill destination[%d]: %v", i, err)
		}
	}

	// One instance on the source, put into the handoff state.
	moving, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), admitMB, src.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance(source): %v", err)
	}
	if err := fx.Store.MarkInstanceMigrating(fx.Ctx, moving.ID, src.ID, "mig-lease-token"); err != nil {
		t.Fatalf("MarkInstanceMigrating: %v", err)
	}

	// Migrating to a full destination must be refused.
	err = fx.Store.MigrateInstanceOwner(fx.Ctx, moving.ID, src.ID, dst.ID, "mig-lease-token")
	if !errors.Is(err, state.ErrNodeCapacity) {
		t.Fatalf("migration into a full node err = %v, want state.ErrNodeCapacity", err)
	}
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, dst.ID); err != nil {
		t.Fatalf("ComputeNodeUsedMB(dst): %v", err)
	} else if got != ceilingMB {
		t.Errorf("refused migration left destination at %d MB, want %d — the move was not rolled back", got, ceilingMB)
	}
	// The instance must still belong to the source, still mid-handoff, so the
	// orchestrator can roll it back rather than losing track of it.
	if ins, err := fx.Store.InstanceByID(fx.Ctx, moving.ID); err != nil {
		t.Fatalf("InstanceByID: %v", err)
	} else if ins.NodeID != src.ID {
		t.Errorf("refused migration moved the row anyway: node=%s want %s", ins.NodeID, src.ID)
	}

	// A destination with room accepts the same transfer.
	roomy := mkNode("mig-roomy")
	if err := fx.Store.MigrateInstanceOwner(fx.Ctx, moving.ID, src.ID, roomy.ID, "mig-lease-token"); err != nil {
		t.Fatalf("migration into a node with headroom: %v", err)
	}
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, roomy.ID); err != nil {
		t.Fatalf("ComputeNodeUsedMB(roomy): %v", err)
	} else if want := int64(admitMB + api.PerVMOverheadMB); got != want {
		t.Errorf("destination used = %d MB, want %d — the transfer must count on arrival", got, want)
	}
}

func testAppLimits(t *testing.T, fx *Fixture) {
	for _, plan := range api.Plans {
		limits := api.MustLimitsFor(plan)
		acct, err := fx.Store.CreateAccount(fx.Ctx, "limits-"+string(plan)+"-"+uuid.NewString()+"@example.com", plan)
		if err != nil {
			t.Fatalf("CreateAccount(%s): %v", plan, err)
		}
		app, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
			AccountID:      acct.ID,
			Slug:           "limits-" + string(plan) + "-" + uuid.NewString(),
			Type:           state.AppTypeApp,
			RAMMB:          limits.RAMMB,
			MaxConcurrency: limits.MaxConcurrency,
		}, limits)
		if err != nil {
			t.Fatalf("CreateAppIfUnderQuota(%s): %v", plan, err)
		}
		if app.RAMMB != limits.RAMMB || app.MaxConcurrency != limits.MaxConcurrency {
			t.Errorf("%s limits = (ram=%d, concurrency=%d), want (%d, %d)", plan, app.RAMMB, app.MaxConcurrency, limits.RAMMB, limits.MaxConcurrency)
		}
	}
}

func testAppSecretDeliveryVersionFence(t *testing.T, fx *Fixture) {
	const key = "DATABASE_URL"
	scope := api.DefaultEnvScope
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, []byte("cipher-v1")); err != nil {
		t.Fatalf("UpsertAppSecretInScope(v1): %v", err)
	}
	first, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil {
		t.Fatalf("GetAppSecretInScope(v1): %v", err)
	}
	if first.SecretVersion != 1 || first.DeliveryVersion != 1 || first.DeliveryStatus != state.SecretDeliveryPending {
		t.Fatalf("initial secret metadata = revision %d delivery %d status %q, want 1/1/pending", first.SecretVersion, first.DeliveryVersion, first.DeliveryStatus)
	}

	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID, string(state.StateRunning), 256, fx.Node.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := fx.Store.RuntimeAppValuesForDeployment(fx.Ctx, fx.Account.ID, fx.App.ID, fx.Deployment.ID)
	if err != nil {
		t.Fatal(err)
	}
	fence, err := state.NewRuntimeAppSecretFence(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	result := state.AppSecretDeliveryResult{
		Fence:     fence,
		AccountID: fx.Account.ID, AppID: fx.App.ID, WakeID: instance.WakeID,
		InstanceID: instance.ID, Status: state.SecretDeliveryDelivered,
		Candidates: []state.AppSecretDeliveryCandidate{{Scope: scope, Key: key, Version: first.DeliveryVersion}},
	}
	updated, err := fx.Store.RecordAppSecretDelivery(fx.Ctx, result)
	if err != nil || updated != 1 {
		t.Fatalf("RecordAppSecretDelivery(v1): updated=%d err=%v, want 1/nil", updated, err)
	}

	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, []byte("cipher-v2")); err != nil {
		t.Fatalf("UpsertAppSecretInScope(v2): %v", err)
	}
	rotated, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil {
		t.Fatalf("GetAppSecretInScope(v2): %v", err)
	}
	if rotated.SecretVersion != 2 || rotated.DeliveryVersion != 2 || rotated.DeliveredVersion != 1 || rotated.DeliveryStatus != state.SecretDeliveryPending {
		t.Fatalf("rotated secret metadata = revision %d current %d delivered %d status %q, want 2/2/1/pending", rotated.SecretVersion, rotated.DeliveryVersion, rotated.DeliveredVersion, rotated.DeliveryStatus)
	}

	updated, err = fx.Store.RecordAppSecretDelivery(fx.Ctx, result)
	if !errors.Is(err, state.ErrConflict) || updated != 0 {
		t.Fatalf("stale RecordAppSecretDelivery(v1): updated=%d err=%v, want conflict", updated, err)
	}
	current, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil {
		t.Fatalf("GetAppSecretInScope(after stale delivery): %v", err)
	}
	if current.SecretVersion != 2 || current.DeliveryVersion != 2 || current.DeliveryStatus != state.SecretDeliveryPending {
		t.Fatalf("stale delivery changed current metadata = revision %d delivery %d status %q, want 2/2/pending", current.SecretVersion, current.DeliveryVersion, current.DeliveryStatus)
	}
	if err := fx.Store.ResealAppSecretWithKidAndValueHashInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, "rekeyed", "1111111111111111", []byte("cipher-resealed")); err != nil {
		t.Fatalf("ResealAppSecretWithKidAndValueHashInScope: %v", err)
	}
	resealed, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil || resealed.SecretVersion != 2 || resealed.DeliveryVersion != 2 {
		t.Fatalf("reseal changed secret revision: secret=%+v err=%v", resealed, err)
	}
}

func testAppSecretClassSurvivesLegacyWrites(t *testing.T, fx *Fixture) {
	const (
		scope     = "ephemeral-conformance"
		key       = "SESSION_TOKEN"
		legacyKey = "LEGACY_TOKEN"
	)
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, legacyKey, []byte("legacy-cipher")); err != nil {
		t.Fatalf("legacy upsert: %v", err)
	}
	legacy, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, legacyKey)
	if err != nil || legacy.SecretClass != state.SecretClassPersistent {
		t.Fatalf("legacy-created secret class = %v, err=%v; want persistent", legacy, err)
	}
	if err := fx.Store.UpsertAppSecretWithClassInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, "kid-v1", "hash-v1", "", []byte("cipher-v1")); err != nil {
		t.Fatalf("default classified upsert: %v", err)
	}
	row, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil || row.SecretClass != state.SecretClassPersistent {
		t.Fatalf("new secret class = %v, err=%v; want persistent", row, err)
	}
	if err := fx.Store.UpsertAppSecretWithClassInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, "kid-v2", "hash-v2", state.SecretClassEphemeral, []byte("cipher-v2")); err != nil {
		t.Fatalf("ephemeral classified upsert: %v", err)
	}
	if err := fx.Store.UpsertAppSecretWithKidAndValueHashInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, "kid-v3", "hash-v3", []byte("cipher-v3")); err != nil {
		t.Fatalf("legacy upsert: %v", err)
	}
	row, err = fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil || row.SecretClass != state.SecretClassEphemeral {
		t.Fatalf("legacy write class = %v, err=%v; want ephemeral", row, err)
	}
	if err := fx.Store.UpsertAppSecretWithClassInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, "kid-v4", "hash-v4", state.SecretClassPersistent, []byte("cipher-v4")); err != nil {
		t.Fatalf("explicit persistent upsert: %v", err)
	}
	row, err = fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil || row.SecretClass != state.SecretClassPersistent {
		t.Fatalf("explicit persistent class = %v, err=%v; want persistent", row, err)
	}
	if err := fx.Store.UpsertAppSecretWithClassInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, "kid-v5", "hash-v5", "unknown", []byte("cipher-v5")); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("invalid class error = %v, want ErrInvalidArgument", err)
	}
}

func testAppSecretRuntimeReloadVersionFence(t *testing.T, fx *Fixture) {
	const key = "DATABASE_URL"
	scope := api.DefaultEnvScope
	if err := fx.Store.SetDeploymentSecretReloadSignal(fx.Ctx, fx.Deployment.ID, "SIGHUP"); err != nil {
		t.Fatalf("SetDeploymentSecretReloadSignal: %v", err)
	}
	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 256, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	unreported, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 256, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance(unreported): %v", err)
	}
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, []byte("cipher-v1")); err != nil {
		t.Fatalf("UpsertAppSecretInScope(v1): %v", err)
	}
	result := state.AppSecretRuntimeReloadResult{
		AccountID: fx.Account.ID, AppID: fx.App.ID, InstanceID: instance.ID,
		Revision: strings.Repeat("a", 64), Projection: state.SecretReloadProjectionUpdated,
		Signal:     state.SecretReloadSignalSent,
		Candidates: []state.AppSecretDeliveryCandidate{{Scope: scope, Key: key, Version: 1}},
	}
	updated, err := fx.Store.RecordAppSecretRuntimeReload(fx.Ctx, result)
	if err != nil || updated != 1 {
		t.Fatalf("RecordAppSecretRuntimeReload(v1): updated=%d err=%v, want 1/nil", updated, err)
	}
	observations, err := fx.Store.ListAppSecretRuntimeReloadObservations(fx.Ctx, fx.Account.ID, fx.App.ID, scope)
	if err != nil || len(observations) != 1 || observations[0].InstanceID != instance.ID || observations[0].Version != 1 {
		t.Fatalf("ListAppSecretRuntimeReloadObservations(v1) = %+v, %v", observations, err)
	}
	targets, err := fx.Store.ListAppSecretRuntimeReloadTargets(fx.Ctx, fx.Account.ID, fx.App.ID, scope)
	if err != nil || len(targets) != 2 {
		t.Fatalf("ListAppSecretRuntimeReloadTargets(v1) = %+v, %v; want reported and unreported active targets", targets, err)
	}
	var sawUnreported bool
	for _, target := range targets {
		if target.InstanceID == unreported.ID {
			sawUnreported = !target.Reported && target.ReloadSupport == "enabled"
		}
	}
	if !sawUnreported {
		t.Fatalf("target roster omitted the unreported reload-enabled runtime: %+v", targets)
	}
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, []byte("cipher-v2")); err != nil {
		t.Fatalf("UpsertAppSecretInScope(v2): %v", err)
	}
	updated, err = fx.Store.RecordAppSecretRuntimeReload(fx.Ctx, result)
	if !errors.Is(err, state.ErrConflict) || updated != 0 {
		t.Fatalf("stale RecordAppSecretRuntimeReload(v1): updated=%d err=%v, want conflict", updated, err)
	}
	current, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil {
		t.Fatalf("GetAppSecretInScope(after stale runtime reload): %v", err)
	}
	if current.DeliveryVersion != 2 || current.LastRuntimeReloadVersion != 1 {
		t.Fatalf("stale runtime reload changed current metadata = current %d observed %d, want 2/1", current.DeliveryVersion, current.LastRuntimeReloadVersion)
	}
	result.Candidates[0].Version = 2
	result.Revision = strings.Repeat("b", 64)
	if updated, err := fx.Store.RecordAppSecretRuntimeReload(fx.Ctx, result); err != nil || updated != 1 {
		t.Fatalf("RecordAppSecretRuntimeReload(v2): updated=%d err=%v", updated, err)
	}
	ack := state.AppSecretRuntimeReloadAckResult{
		AccountID: fx.Account.ID, AppID: fx.App.ID, InstanceID: instance.ID,
		Revision: result.Revision, Status: state.SecretApplicationReloadAckApplied,
		Candidates: []state.AppSecretDeliveryCandidate{{Scope: scope, Key: key, Version: 2}},
	}
	if updated, err := fx.Store.RecordAppSecretRuntimeReloadAck(fx.Ctx, ack); err != nil || updated != 1 {
		t.Fatalf("RecordAppSecretRuntimeReloadAck(v2): updated=%d err=%v", updated, err)
	}
	observations, err = fx.Store.ListAppSecretRuntimeReloadObservations(fx.Ctx, fx.Account.ID, fx.App.ID, scope)
	if err != nil || len(observations) != 1 || observations[0].ApplicationAckVersion != 2 || observations[0].ApplicationAck != state.SecretApplicationReloadAckApplied {
		t.Fatalf("ListAppSecretRuntimeReloadObservations(app ack) = %+v, %v", observations, err)
	}
}

func testAppSecretRuntimeProcessGenerationFence(t *testing.T, fx *Fixture) {
	const (
		key      = "DATABASE_URL"
		revision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	scope := api.DefaultEnvScope
	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 256, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, []byte("cipher")); err != nil {
		t.Fatalf("UpsertAppSecretInScope: %v", err)
	}
	secret, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil {
		t.Fatalf("GetAppSecretInScope: %v", err)
	}
	candidates := []state.AppSecretDeliveryCandidate{{Scope: scope, Key: key, Version: secret.DeliveryVersion}}
	if updated, err := fx.Store.RecordAppSecretRuntimeReload(fx.Ctx, state.AppSecretRuntimeReloadResult{
		AccountID: fx.Account.ID, AppID: fx.App.ID, InstanceID: instance.ID,
		Revision: revision, Projection: state.SecretReloadProjectionUpdated,
		Signal: state.SecretReloadSignalNotAttempted, Candidates: candidates,
	}); err != nil || updated != 1 {
		t.Fatalf("RecordAppSecretRuntimeReload: updated=%d err=%v", updated, err)
	}
	process := func(generation, previous string) state.AppSecretRuntimeProcess {
		return state.AppSecretRuntimeProcess{AccountID: fx.Account.ID, AppID: fx.App.ID, InstanceID: instance.ID,
			Generation: generation, PreviousGeneration: previous}
	}
	ack := func(generation string) error {
		t.Helper()
		updated, err := fx.Store.RecordAppSecretRuntimeReloadAck(fx.Ctx, state.AppSecretRuntimeReloadAckResult{
			AccountID: fx.Account.ID, AppID: fx.App.ID, InstanceID: instance.ID, Generation: generation,
			Revision: revision, Status: state.SecretApplicationReloadAckApplied, Candidates: candidates,
		})
		if err == nil && updated != 1 {
			return fmt.Errorf("updated %d ACK rows, want 1", updated)
		}
		return err
	}
	observedAckGeneration := func() string {
		t.Helper()
		observations, err := fx.Store.ListAppSecretRuntimeReloadObservations(fx.Ctx, fx.Account.ID, fx.App.ID, scope)
		if err != nil || len(observations) != 1 {
			t.Fatalf("ListAppSecretRuntimeReloadObservations = %+v, %v; want one observation", observations, err)
		}
		return observations[0].ApplicationAckGeneration
	}

	first, second, third := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, process(first, "")); err != nil {
		t.Fatalf("BeginAppSecretRuntimeProcess(first): %v", err)
	}
	if err := ack(first); err != nil {
		t.Fatalf("ACK first process: %v", err)
	}
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, process(first, "")); err != nil {
		t.Fatalf("idempotent BeginAppSecretRuntimeProcess(first): %v", err)
	}
	if got := observedAckGeneration(); got != first {
		t.Fatalf("idempotent begin cleared the current ACK generation: %q", got)
	}
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, process(second, first)); err != nil {
		t.Fatalf("BeginAppSecretRuntimeProcess(replacement): %v", err)
	}
	if got := observedAckGeneration(); got != "" {
		t.Fatalf("process replacement retained stale ACK generation %q", got)
	}
	if err := ack(first); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("accepted stale process ACK: %v", err)
	}
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, process(third, "")); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("accepted replacement without previous generation: %v", err)
	}
	if err := fx.Store.RetireAppSecretRuntimeProcess(fx.Ctx, process(first, "")); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("retired a stale process generation: %v", err)
	}
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, process(third, second)); err != nil {
		t.Fatalf("BeginAppSecretRuntimeProcess(second replacement): %v", err)
	}
	if err := ack(third); err != nil {
		t.Fatalf("ACK third process: %v", err)
	}
	if err := fx.Store.RetireAppSecretRuntimeProcess(fx.Ctx, process(third, "")); err != nil {
		t.Fatalf("RetireAppSecretRuntimeProcess: %v", err)
	}
	if got := observedAckGeneration(); got != "" {
		t.Fatalf("retiring a process retained stale ACK generation %q", got)
	}
	if err := fx.Store.RetireAppSecretRuntimeProcess(fx.Ctx, process(third, "")); err != nil {
		t.Fatalf("idempotent RetireAppSecretRuntimeProcess: %v", err)
	}
	if err := ack(third); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("accepted ACK from a retired process: %v", err)
	}
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, process(third, third)); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("reactivated a retired generation: %v", err)
	}
	// ADR-508 amendment 1: a guest process attempt that vmmd started after a
	// registration (a restore that fell back to cold boot under the same
	// instance) may replace it without knowing its generation; a start from
	// an attempt that predates the registration is still fenced.
	live, stray, fresh := strings.Repeat("d", 32), strings.Repeat("e", 32), strings.Repeat("f", 32)
	// Register a minute ago: a replacement stamped time.Now() right after an
	// unstamped registration can share its microsecond and not be "later".
	registered := process(live, third)
	registered.AttemptedAt = time.Now().Add(-time.Minute)
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, registered); err != nil {
		t.Fatalf("BeginAppSecretRuntimeProcess(after retire): %v", err)
	}
	earlier := process(stray, "")
	earlier.ProcessStartedAt = time.Now().Add(-time.Hour)
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, earlier); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("an earlier process attempt replaced a later registration: %v", err)
	}
	replacement := process(fresh, "")
	replacement.ProcessStartedAt = time.Now()
	if err := fx.Store.BeginAppSecretRuntimeProcess(fx.Ctx, replacement); err != nil {
		t.Fatalf("a later process attempt was fenced by the replaced attempt's registration: %v", err)
	}
	if err := ack(live); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("accepted ACK from the replaced attempt's process: %v", err)
	}
	if err := ack(fresh); err != nil {
		t.Fatalf("ACK the replacement attempt's process: %v", err)
	}
}

func testSidecarSecretReloadSignal(t *testing.T, fx *Fixture) {
	const scope = "sidecar-signal"
	deployment, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("a", 64),
		Status: state.DeployLive, Scope: scope,
		Sidecars: json.RawMessage(`[{"name":"worker","type":"sidecar","env_secrets":{"DATABASE_URL":"secret:DATABASE_URL"}}]`),
	})
	if err != nil {
		t.Fatalf("CreateDeployment(sidecar): %v", err)
	}
	if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, deployment.ID,
		string(state.StateRunning), 256, fx.Node.ID, uuid.NewString()); err != nil {
		t.Fatalf("CreateInstance(sidecar): %v", err)
	}
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, "DATABASE_URL", []byte("cipher")); err != nil {
		t.Fatalf("UpsertAppSecretInScope(sidecar): %v", err)
	}
	if err := fx.Store.SetDeploymentSidecarSecretReloadSignal(fx.Ctx, deployment.ID, "worker", ""); err != nil {
		t.Fatalf("SetDeploymentSidecarSecretReloadSignal(disabled): %v", err)
	}
	targets, err := fx.Store.ListAppSecretRuntimeReloadTargets(fx.Ctx, fx.Account.ID, fx.App.ID, scope)
	if err != nil || len(targets) != 1 || targets[0].WorkloadName != "worker" || targets[0].ReloadSupport != "disabled" {
		t.Fatalf("sidecar targets with reload disabled = %+v, %v; want one disabled worker target", targets, err)
	}
	if err := fx.Store.SetDeploymentSidecarSecretReloadSignal(fx.Ctx, deployment.ID, "worker", "SIGHUP"); err != nil {
		t.Fatalf("SetDeploymentSidecarSecretReloadSignal(enabled): %v", err)
	}
	targets, err = fx.Store.ListAppSecretRuntimeReloadTargets(fx.Ctx, fx.Account.ID, fx.App.ID, scope)
	if err != nil || len(targets) != 1 || targets[0].WorkloadName != "worker" || targets[0].ReloadSupport != "enabled" {
		t.Fatalf("sidecar targets with reload enabled = %+v, %v; want one enabled worker target", targets, err)
	}
}

func testAppSecretRevocationAckSurvivesDeletion(t *testing.T, fx *Fixture) {
	t.Helper()
	scope, key := api.DefaultEnvScope, "DATABASE_URL"
	if err := fx.Store.UpsertAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key, []byte("sealed-secret")); err != nil {
		t.Fatalf("UpsertAppSecretInScope: %v", err)
	}
	instance, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID,
		string(state.StateRunning), 256, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	revocation, err := fx.Store.DeleteAppSecretInScopeWithRevocation(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key)
	if err != nil {
		t.Fatalf("DeleteAppSecretInScopeWithRevocation: %v", err)
	}
	if revocation.ID == "" || len(revocation.Targets) != 1 || revocation.Targets[0].InstanceID != instance.ID {
		t.Fatalf("revocation = %+v; want one target for active instance %s", revocation, instance.ID)
	}
	if _, err := fx.Store.GetAppSecretInScope(fx.Ctx, fx.Account.ID, fx.App.ID, scope, key); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("GetAppSecretInScope(after delete) error = %v, want ErrNotFound", err)
	}
	status, err := fx.Store.GetAppSecretRevocation(fx.Ctx, fx.Account.ID, fx.App.ID, revocation.ID)
	if err != nil || len(status.Targets) != 1 || status.Targets[0].Status != "pending" {
		t.Fatalf("GetAppSecretRevocation(pending) = %+v, %v; want one pending target", status, err)
	}
	ack := state.AppSecretRuntimeReloadAckResult{
		AccountID: fx.Account.ID, AppID: fx.App.ID, InstanceID: instance.ID,
		Revision: strings.Repeat("c", 64), Status: state.SecretApplicationReloadAckApplied,
	}
	if updated, err := fx.Store.RecordAppSecretRuntimeReloadAck(fx.Ctx, ack); err != nil || updated != 1 {
		t.Fatalf("RecordAppSecretRuntimeReloadAck(after delete): updated=%d err=%v, want 1/nil", updated, err)
	}
	status, err = fx.Store.GetAppSecretRevocation(fx.Ctx, fx.Account.ID, fx.App.ID, revocation.ID)
	if err != nil || len(status.Targets) != 1 || status.Targets[0].Status != "applied" {
		t.Fatalf("GetAppSecretRevocation(applied) = %+v, %v; want applied target", status, err)
	}
	progress, acknowledged, pending := status.Progress()
	if progress != "complete" || acknowledged != 1 || pending != 0 {
		t.Fatalf("revocation progress = %q, acknowledged=%d pending=%d; want complete/1/0", progress, acknowledged, pending)
	}
}

func testVmmdUpsertPreservesOperatorState(t *testing.T, fx *Fixture) {
	operatorNode, err := fx.Store.CreateComputeNode(fx.Ctx, state.ComputeNode{
		Name:               "operator-" + uuid.NewString(),
		TargetURL:          "unix:///run/faas/operator-vmmd.sock",
		VPCPUs:             2,
		MemMB:              4096,
		MaxConcurrency:     10,
		AdmissionCeilingMB: 4096,
		VCPUBudget:         2,
		Lifecycle:          state.NodeLifecycleDraining,
	})
	if err != nil {
		t.Fatalf("CreateComputeNode: %v", err)
	}
	updated, err := fx.Store.UpsertComputeNodeFromVmmd(fx.Ctx, state.ComputeNode{
		Name:               operatorNode.Name,
		TargetURL:          "unix:///run/faas/vmmd-restarted.sock",
		VPCPUs:             8,
		MemMB:              8192,
		MaxConcurrency:     40,
		AdmissionCeilingMB: 8192,
		VCPUBudget:         8,
		Lifecycle:          state.NodeLifecycleActive,
	})
	if err != nil {
		t.Fatalf("UpsertComputeNodeFromVmmd: %v", err)
	}
	if updated.ID != operatorNode.ID {
		t.Errorf("upsert changed id from %q to %q", operatorNode.ID, updated.ID)
	}
	if updated.TargetURL != operatorNode.TargetURL {
		t.Errorf("upsert changed operator target URL to %q", updated.TargetURL)
	}
	if updated.Lifecycle != state.NodeLifecycleDraining || updated.Active {
		t.Errorf("upsert changed operator lifecycle to %q (active=%v)", updated.Lifecycle, updated.Active)
	}
	if updated.MemMB != 8192 || updated.MaxConcurrency != 40 || updated.VCPUBudget != 8 {
		t.Errorf("upsert did not refresh vmmd capacity: %+v", updated)
	}
}

func testDeploymentLivePointer(t *testing.T, fx *Fixture) {
	next, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID:       fx.App.ID,
		Kind:        state.DeploymentKindImage,
		ImageDigest: "sha256:next",
		Status:      state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	if err := fx.Store.MarkDeploymentLive(fx.Ctx, next.ID); err != nil {
		t.Fatalf("MarkDeploymentLive: %v", err)
	}
	live, err := fx.Store.LiveDeployment(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("LiveDeployment: %v", err)
	}
	if live.ID != next.ID {
		t.Fatalf("live deployment = %q, want %q", live.ID, next.ID)
	}
	old, err := fx.Store.DeploymentByID(fx.Ctx, fx.Deployment.ID)
	if err != nil {
		t.Fatalf("DeploymentByID(old): %v", err)
	}
	if old.Status != state.DeploySuperseded {
		t.Errorf("old deployment status = %q, want %q", old.Status, state.DeploySuperseded)
	}
}

func testGitHubDeploymentPromotionFence(t *testing.T, fx *Fixture) {
	older, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: state.DeploymentKindGitHub, CommitSHA: strings.Repeat("a", 40),
	})
	if err != nil {
		t.Fatalf("CreateDeployment(older GitHub revision): %v", err)
	}
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, older.ID, state.DeployBuilding, ""); err != nil {
		t.Fatalf("UpdateDeploymentStatus(older): %v", err)
	}
	newer, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: state.DeploymentKindGitHub, CommitSHA: strings.Repeat("b", 40),
	})
	if err != nil {
		t.Fatalf("CreateDeployment(newer GitHub revision): %v", err)
	}
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, newer.ID, state.DeployBuilding, ""); err != nil {
		t.Fatalf("UpdateDeploymentStatus(newer): %v", err)
	}
	if newer.Revision <= older.Revision {
		t.Fatalf("GitHub deployment revisions older=%d newer=%d; want monotonic increase", older.Revision, newer.Revision)
	}
	if err := fx.Store.MarkGitDrivenDeploymentLiveIfLatest(fx.Ctx, older.ID); !errors.Is(err, state.ErrDeploymentSuperseded) {
		t.Fatalf("stale GitHub promotion = %v, want ErrDeploymentSuperseded", err)
	}
	stale, err := fx.Store.DeploymentByID(fx.Ctx, older.ID)
	if err != nil || stale.Status != state.DeploySuperseded {
		t.Fatalf("stale GitHub deployment = %+v, %v; want superseded", stale, err)
	}
	live, err := fx.Store.LiveDeployment(fx.Ctx, fx.App.ID)
	if err != nil || live.ID != fx.Deployment.ID || live.Status != state.DeployLive {
		t.Fatalf("live deployment after stale promotion = %+v, %v; want existing live deployment", live, err)
	}
	if err := fx.Store.MarkGitDrivenDeploymentLiveIfLatest(fx.Ctx, newer.ID); err != nil {
		t.Fatalf("latest GitHub promotion: %v", err)
	}
	live, err = fx.Store.LiveDeployment(fx.Ctx, fx.App.ID)
	if err != nil || live.ID != newer.ID || live.Status != state.DeployLive {
		t.Fatalf("live deployment after latest promotion = %+v, %v; want latest GitHub revision", live, err)
	}
}

func testGitDrivenDeploymentPromotionFence(t *testing.T, fx *Fixture) {
	testLatestDeploymentPromotionFence(t, fx, state.DeploymentKindGitHub)
}

func testImageDeploymentPromotionFence(t *testing.T, fx *Fixture) {
	testLatestDeploymentPromotionFence(t, fx, state.DeploymentKindImage)
}

func testLatestDeploymentPromotionFence(t *testing.T, fx *Fixture, kind state.DeploymentKind) {
	older, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: kind, Scope: "staging",
		CommitSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ImageDigest: "sha256:older",
	})
	if err != nil {
		t.Fatalf("CreateDeployment(older staging): %v", err)
	}
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, older.ID, state.DeployBuilding, ""); err != nil {
		t.Fatalf("UpdateDeploymentStatus(older staging): %v", err)
	}
	newer, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: kind, Scope: "staging",
		CommitSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ImageDigest: "sha256:newer",
	})
	if err != nil {
		t.Fatalf("CreateDeployment(newer staging): %v", err)
	}
	if err := fx.Store.UpdateDeploymentStatus(fx.Ctx, newer.ID, state.DeployBuilding, ""); err != nil {
		t.Fatalf("UpdateDeploymentStatus(newer staging): %v", err)
	}
	if newer.Revision <= older.Revision {
		t.Fatalf("staging deployment revisions older=%d newer=%d; want monotonic increase", older.Revision, newer.Revision)
	}
	if _, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: kind, Scope: "production",
		CommitSHA: "cccccccccccccccccccccccccccccccccccccccc", ImageDigest: "sha256:production",
	}); err != nil {
		t.Fatalf("CreateDeployment(newer production): %v", err)
	}
	if err := fx.Store.MarkDeploymentLiveIfLatest(fx.Ctx, older.ID); !errors.Is(err, state.ErrDeploymentSuperseded) {
		t.Fatalf("older staging promotion = %v, want ErrDeploymentSuperseded", err)
	}
	oldRow, err := fx.Store.DeploymentByID(fx.Ctx, older.ID)
	if err != nil || oldRow.Status != state.DeploySuperseded {
		t.Fatalf("older staging deployment = (%+v, %v), want superseded", oldRow, err)
	}
	stable, err := fx.Store.DeploymentByID(fx.Ctx, fx.Deployment.ID)
	if err != nil || stable.Status != state.DeployLive {
		t.Fatalf("existing live deployment = (%+v, %v), want live", stable, err)
	}
	if err := fx.Store.MarkDeploymentLiveIfLatest(fx.Ctx, newer.ID); err != nil {
		t.Fatalf("newest staging promotion was blocked by a different scope: %v", err)
	}
	newRow, err := fx.Store.DeploymentByID(fx.Ctx, newer.ID)
	if err != nil || newRow.Status != state.DeployLive {
		t.Fatalf("newest staging deployment = (%+v, %v), want live", newRow, err)
	}
}

func testPrepareDeploymentRollback(t *testing.T, fx *Fixture) {
	current, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID:       fx.App.ID,
		Kind:        state.DeploymentKindImage,
		ImageDigest: "sha256:rollback-current",
		Status:      state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(current): %v", err)
	}
	if err := fx.Store.MarkDeploymentLive(fx.Ctx, current.ID); err != nil {
		t.Fatalf("MarkDeploymentLive(current): %v", err)
	}

	prepared, err := fx.Store.PrepareDeploymentRollback(fx.Ctx, fx.App.ID, fx.Deployment.ID)
	if err != nil {
		t.Fatalf("PrepareDeploymentRollback: %v", err)
	}
	if prepared.Status != state.DeploySnapshotting || prepared.TrafficPercent != 0 ||
		prepared.RolloutState != "pending" || prepared.CanaryPreset != "none" {
		t.Fatalf("prepared rollback target = %+v", prepared)
	}
	// ADR-1446: imaged reads this marker to promote the older revision
	// without the latest-revision fence.
	if markers, ok := fx.Store.(state.RollbackPreparedStore); ok {
		isPrepared, err := markers.DeploymentRollbackPrepared(fx.Ctx, fx.Deployment.ID)
		if err != nil || !isPrepared {
			t.Fatalf("DeploymentRollbackPrepared(target) = %v, %v; want true", isPrepared, err)
		}
		isPrepared, err = markers.DeploymentRollbackPrepared(fx.Ctx, current.ID)
		if err != nil || isPrepared {
			t.Fatalf("DeploymentRollbackPrepared(current) = %v, %v; want false", isPrepared, err)
		}
	}
	live, err := fx.Store.LiveDeployment(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("LiveDeployment: %v", err)
	}
	if live.ID != current.ID || live.Status != state.DeployLive {
		t.Fatalf("current release changed during rollback preparation: %+v", live)
	}
	if _, err := fx.Store.PrepareDeploymentRollback(fx.Ctx, fx.App.ID, current.ID); !errors.Is(err, state.ErrRollbackTargetAlreadyLive) {
		t.Fatalf("PrepareDeploymentRollback(live target) = %v, want ErrRollbackTargetAlreadyLive", err)
	}
}

func testServiceRolloutAbortHandoff(t *testing.T, fx *Fixture) {
	started := time.Now().UTC().Add(-time.Minute)
	candidate, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID:            fx.App.ID,
		Kind:             state.DeploymentKindImage,
		ImageDigest:      "sha256:conformance-service-next",
		Status:           state.DeployPending,
		Scope:            state.DefaultEnvScope,
		TrafficPercent:   0,
		RolloutState:     "rolling_out",
		RolloutStartedAt: &started,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(service rollout): %v", err)
	}
	if err := fx.Store.MarkDeploymentLive(fx.Ctx, candidate.ID); err != nil {
		t.Fatalf("MarkDeploymentLive(service rollout): %v", err)
	}

	handoff := state.ServiceRolloutHandoff{
		Action:                  state.ServiceRolloutActionAbort,
		Phase:                   state.ServiceRolloutPhasePending,
		PredecessorDeploymentID: fx.Deployment.ID,
		Generation:              42,
		ExpectedGateways:        []string{"gateway-a", "gateway-b"},
		MissingGateways:         []string{"gateway-a", "gateway-b"},
		Reason:                  "conformance abort",
		StartedAt:               &started,
		UpdatedAt:               &started,
	}
	requested, err := fx.Store.UpdateServiceRolloutHandoff(fx.Ctx, candidate.ID, handoff)
	if err != nil {
		t.Fatalf("UpdateServiceRolloutHandoff(pending): %v", err)
	}
	if !reflect.DeepEqual(requested.ServiceRolloutHandoff, handoff) {
		t.Fatalf("pending handoff = %+v, want %+v", requested.ServiceRolloutHandoff, handoff)
	}
	if _, err := fx.Store.UpdateServiceRolloutHandoff(fx.Ctx, candidate.ID, state.ServiceRolloutHandoff{Action: "invalid", Phase: state.ServiceRolloutPhasePending}); !errors.Is(err, state.ErrServiceRolloutInvalid) {
		t.Fatalf("UpdateServiceRolloutHandoff(invalid action) = %v, want ErrServiceRolloutInvalid", err)
	}

	routing, err := fx.Store.BeginServiceRolloutAbort(fx.Ctx, candidate.ID)
	if err != nil {
		t.Fatalf("BeginServiceRolloutAbort: %v", err)
	}
	if routing.Status != state.DeployLive || routing.TrafficPercent != 0 || routing.RolloutState != "rolling_out" {
		t.Fatalf("candidate during reverse handoff = %+v, want live/0/rolling_out", routing)
	}
	if got := routing.ServiceRolloutHandoff; got.Action != state.ServiceRolloutActionAbort || got.Phase != state.ServiceRolloutPhaseRouting || got.PredecessorDeploymentID != fx.Deployment.ID || got.RetryCount != 1 || got.Generation != 42 {
		t.Fatalf("routing handoff = %+v, want abort/routing/predecessor/retry=1/generation=42", got)
	}
	stalePromotion := routing.ServiceRolloutHandoff
	stalePromotion.Action = state.ServiceRolloutActionPromote
	if _, err := fx.Store.UpdateServiceRolloutHandoff(fx.Ctx, candidate.ID, stalePromotion); !errors.Is(err, state.ErrServiceRolloutInvalid) {
		t.Fatalf("stale promotion replaced abort intent: %v", err)
	}
	staleGeneration := routing.ServiceRolloutHandoff
	staleGeneration.Generation--
	if _, err := fx.Store.UpdateServiceRolloutHandoff(fx.Ctx, candidate.ID, staleGeneration); !errors.Is(err, state.ErrServiceRolloutInvalid) {
		t.Fatalf("stale generation replaced newer routing state: %v", err)
	}
	unchanged, err := fx.Store.DeploymentByID(fx.Ctx, candidate.ID)
	if err != nil || unchanged.ServiceRolloutHandoff.Action != state.ServiceRolloutActionAbort || unchanged.ServiceRolloutHandoff.Generation != 42 {
		t.Fatalf("abort intent changed after stale updates: handoff=%+v err=%v", unchanged.ServiceRolloutHandoff, err)
	}
	predecessor, err := fx.Store.DeploymentByID(fx.Ctx, fx.Deployment.ID)
	if err != nil {
		t.Fatalf("DeploymentByID(predecessor): %v", err)
	}
	if predecessor.Status != state.DeployLive || predecessor.TrafficPercent != 100 {
		t.Fatalf("predecessor during reverse handoff = %+v, want live/100", predecessor)
	}

	draining := routing.ServiceRolloutHandoff
	draining.Phase = state.ServiceRolloutPhaseDraining
	draining.AcknowledgedGateways = []string{"gateway-a", "gateway-b"}
	draining.MissingGateways = nil
	draining.AcknowledgedAt = draining.UpdatedAt
	updated, err := fx.Store.UpdateServiceRolloutHandoff(fx.Ctx, candidate.ID, draining)
	if err != nil {
		t.Fatalf("UpdateServiceRolloutHandoff(draining): %v", err)
	}
	if !reflect.DeepEqual(updated.ServiceRolloutHandoff, draining) {
		t.Fatalf("draining handoff = %+v, want %+v", updated.ServiceRolloutHandoff, draining)
	}
}

func testUsageRollup(t *testing.T, fx *Fixture) {
	minute := time.Date(2026, 9, 7, 12, 34, 0, 0, time.UTC)
	instanceID := uuid.NewString()
	perSecond := int64(fx.App.RAMMB + api.PerVMOverheadMB)
	firstMBSeconds := perSecond * 2
	if err := fx.Store.AppendUsage(fx.Ctx, fx.Account.ID, fx.App.ID, instanceID, minute, firstMBSeconds, 2, 3, 4, 5, 6, 1, 7); err != nil {
		t.Fatalf("AppendUsage(first): %v", err)
	}
	if err := fx.Store.AppendUsage(fx.Ctx, fx.Account.ID, fx.App.ID, instanceID, minute, 999, 999, 11, 13, 17, 19, 23, 29); err != nil {
		t.Fatalf("AppendUsage(second): %v", err)
	}
	rows, err := fx.Store.UsageByMonth(fx.Ctx, fx.Account.ID, minute)
	if err != nil {
		t.Fatalf("UsageByMonth: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("UsageByMonth rows = %d, want 1", len(rows))
	}
	got := rows[0]
	if got.AppID != fx.App.ID || got.MBSeconds != firstMBSeconds || got.Requests != 2 {
		t.Errorf("billing rollup = %+v, want mb=%d requests=2", got, firstMBSeconds)
	}
	if got.CPUUsec != 14 || got.TXBytes != 17 || got.NetTxBytes != 22 || got.NetRxBytes != 25 || got.ColdBootCount != 24 {
		t.Errorf("telemetry rollup = %+v", got)
	}
}

func testInvalidInstanceState(t *testing.T, fx *Fixture) {
	if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID, "not-a-real-state", 512, fx.Node.ID, uuid.NewString()); err == nil {
		t.Fatal("CreateInstance accepted an invalid state")
	}
	ins, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID, string(state.StateRunning), 512, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	if err := fx.Store.UpdateInstanceState(fx.Ctx, ins.ID, "not-a-real-state"); err == nil {
		t.Fatal("UpdateInstanceState accepted an invalid state")
	}
	got, err := fx.Store.InstanceByID(fx.Ctx, ins.ID)
	if err != nil {
		t.Fatalf("InstanceByID: %v", err)
	}
	if got.State != string(state.StateRunning) {
		t.Errorf("invalid update changed state to %q", got.State)
	}
	if err := fx.Store.UpdateInstanceState(fx.Ctx, ins.ID, string(state.StateParked)); err != nil {
		t.Fatalf("UpdateInstanceState(valid): %v", err)
	}
}

// testLiveStateReaders pins every reader that filters on the three live
// instance states. instances.state is lowercase (machine.go, and the SQL
// CHECK since migration 00001); both stores once compared it against
// 'RUNNING' / 'WAKING' / 'COLD_BOOTING' and so counted nothing:
// PgStore in four SQL statements, MemStore via isInstanceStateLive.
//
// The per-node assertions sum across rows rather than looking a node up by
// name, because PerNodeStats.NodeName is genuinely implementation-defined:
// PgStore joins compute_nodes and returns the name, MemStore returns the
// node uuid and leaves the mapping to the caller. The counts are the
// contract; the label is not.
func testLiveStateReaders(t *testing.T, fx *Fixture) {
	live := []struct {
		st    state.State
		ramMB int
	}{
		{state.StateRunning, 512},
		{state.StateWaking, 256},
		{state.StateColdBooting, 128},
	}
	var wantRAM int64
	for _, l := range live {
		if _, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID, string(l.st), l.ramMB, fx.Node.ID, uuid.NewString()); err != nil {
			t.Fatalf("CreateInstance(%s): %v", l.st, err)
		}
		wantRAM += int64(l.ramMB) + 8
	}
	// A parked instance must not be counted by any of them.
	parked, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID, string(state.StateRunning), 1024, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance(to-park): %v", err)
	}
	if err := fx.Store.UpdateInstanceState(fx.Ctx, parked.ID, string(state.StateParked)); err != nil {
		t.Fatalf("UpdateInstanceState(parked): %v", err)
	}
	const wantLive = 3

	if got, err := fx.Store.ConcurrencyForDeployment(fx.Ctx, fx.App.ID, fx.Deployment.ID); err != nil {
		t.Fatalf("ConcurrencyForDeployment: %v", err)
	} else if got != wantLive {
		t.Errorf("ConcurrencyForDeployment = %d, want %d", got, wantLive)
	}

	if got, err := fx.Store.CountLiveInstancesByDeployment(fx.Ctx, fx.Deployment.ID); err != nil {
		t.Fatalf("CountLiveInstancesByDeployment: %v", err)
	} else if got != wantLive {
		t.Errorf("CountLiveInstancesByDeployment = %d, want %d", got, wantLive)
	}

	rows, err := fx.Store.PerNodeLiveStats(fx.Ctx)
	if err != nil {
		t.Fatalf("PerNodeLiveStats: %v", err)
	}
	var gotLive, gotRunning, gotWaking, gotCold, gotRAM int64
	for _, r := range rows {
		gotLive += r.InstancesLive
		gotRunning += r.InstancesRunning
		gotWaking += r.InstancesWaking
		gotCold += r.InstancesColdBooting
		gotRAM += r.RAMUsedMB
	}
	if gotLive != wantLive {
		t.Errorf("PerNodeLiveStats live total = %d, want %d (zero here means the operator per-node pane reads empty while instances run)", gotLive, wantLive)
	}
	if gotRunning != 1 || gotWaking != 1 || gotCold != 1 {
		t.Errorf("PerNodeLiveStats per-state totals = running %d / waking %d / cold_booting %d, want 1/1/1", gotRunning, gotWaking, gotCold)
	}
	if gotRAM != wantRAM {
		t.Errorf("PerNodeLiveStats RAM total = %d, want %d (plan RAM + 8 per live instance)", gotRAM, wantRAM)
	}

	snap, err := fx.Store.OperatorCapacity(fx.Ctx)
	if err != nil {
		t.Fatalf("OperatorCapacity: %v", err)
	}
	var capLive, capRAM int64
	for _, n := range snap.Nodes {
		capLive += n.InstancesLive
		capRAM += n.RAMUsedMB
	}
	if capLive != wantLive {
		t.Errorf("OperatorCapacity live total = %d, want %d", capLive, wantLive)
	}
	if capRAM != wantRAM {
		t.Errorf("OperatorCapacity RAM total = %d, want %d", capRAM, wantRAM)
	}
	if err := fx.Store.SetAppNodeID(fx.Ctx, fx.App.ID, fx.Node.ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := fx.Store.ListLiveInstancesByNodeID(fx.Ctx, fx.Node.ID); err != nil || len(rows) != wantLive {
		t.Errorf("owned live instances = %d, %v; want %d without parked history", len(rows), err, wantLive)
	}
	if rows, err := fx.Store.ListInstancesByNodeID(fx.Ctx, fx.Node.ID); err != nil || len(rows) != wantLive+1 {
		t.Errorf("owned history = %d, %v; want %d including parked history", len(rows), err, wantLive+1)
	}
	if rows, err := fx.Store.ListLiveInstancesByNodeID(fx.Ctx, uuid.NewString()); err != nil || len(rows) != 0 {
		t.Errorf("another node received owned live instances: %+v, %v", rows, err)
	}
}

// testFrozenInstanceState pins ADR-1151's FROZEN state: an idle VM kept
// paused in memory. It is listed with the resident instances (the reaper parks
// it after FrozenTTL; `gregale ps` shows it), holds no serving concurrency, is
// left out of the ram_mb+8 node usage (admission books its measured memory),
// and thaws back to RUNNING.
func testFrozenInstanceState(t *testing.T, fx *Fixture) {
	ins, err := fx.Store.CreateInstance(fx.Ctx, fx.App.ID, fx.Deployment.ID, string(state.StateRunning), 256, fx.Node.ID, uuid.NewString())
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	if err := fx.Store.UpdateInstanceStateIf(fx.Ctx, ins.ID, string(state.StateRunning), string(state.StateFrozen)); err != nil {
		t.Fatalf("freeze RUNNING -> FROZEN: %v", err)
	}
	if got, err := fx.Store.ConcurrencyForDeployment(fx.Ctx, fx.App.ID, fx.Deployment.ID); err != nil || got != 0 {
		t.Errorf("ConcurrencyForDeployment = %d, %v; want 0 (frozen holds no concurrency)", got, err)
	}
	if got, err := fx.Store.CountLiveInstancesByDeployment(fx.Ctx, fx.Deployment.ID); err != nil || got != 0 {
		t.Errorf("CountLiveInstancesByDeployment = %d, %v; want 0", got, err)
	}
	if got, err := fx.Store.ComputeNodeUsedMB(fx.Ctx, fx.Node.ID); err != nil || got != 0 {
		t.Errorf("ComputeNodeUsedMB = %d, %v; want 0 (frozen is charged measured memory, not ram_mb+8)", got, err)
	}
	listed := func(rows []state.Instance) bool {
		for _, row := range rows {
			if row.ID == ins.ID {
				return row.State == string(state.StateFrozen)
			}
		}
		return false
	}
	if all, err := fx.Store.ListAllInstances(fx.Ctx); err != nil || !listed(all) {
		t.Errorf("ListAllInstances does not list the frozen instance (err %v)", err)
	}
	type activeLister interface {
		ListActiveInstancesForApp(ctx context.Context, appID string, limit int) ([]state.Instance, error)
	}
	if lister, ok := fx.Store.(activeLister); ok {
		if active, err := lister.ListActiveInstancesForApp(fx.Ctx, fx.App.ID, 100); err != nil || !listed(active) {
			t.Errorf("ListActiveInstancesForApp (the `ps` read) does not list the frozen instance (err %v)", err)
		}
	}
	if err := fx.Store.UpdateInstanceStateIf(fx.Ctx, ins.ID, string(state.StateFrozen), string(state.StateRunning)); err != nil {
		t.Fatalf("thaw FROZEN -> RUNNING: %v", err)
	}
	if got, err := fx.Store.ConcurrencyForDeployment(fx.Ctx, fx.App.ID, fx.Deployment.ID); err != nil || got != 1 {
		t.Errorf("ConcurrencyForDeployment after thaw = %d, %v; want 1", got, err)
	}
}

// testAccountCredits pins the credit ledger: what is issued, what is
// visible for consumption, what a consumption deducts, and — the part that
// costs real money if the two stores disagree — that re-consuming the same
// provider invoice is a no-op rather than a second deduction.
func testAccountCredits(t *testing.T, fx *Fixture) {
	mk := func(cents int64, reason string, expires *time.Time) state.AccountCredit {
		c, err := fx.Store.CreateAccountCredit(fx.Ctx, state.AccountCredit{
			AccountID:      fx.Account.ID,
			CentsRemaining: cents,
			Reason:         reason,
			ExpiresAt:      expires,
		})
		if err != nil {
			t.Fatalf("CreateAccountCredit(%s): %v", reason, err)
		}
		if c.ID == "" {
			t.Fatalf("CreateAccountCredit(%s) returned no ID", reason)
		}
		return c
	}
	past := time.Now().Add(-time.Hour)
	mk(500, "goodwill", nil)
	mk(300, "promo", nil)
	mk(900, "expired", &past)

	// An expired credit must not be consumable. If one store filters on
	// expires_at and the other does not, a customer is billed against
	// money that is gone.
	active, err := fx.Store.ListActiveCreditsForConsumption(fx.Ctx, fx.Account.ID)
	if err != nil {
		t.Fatalf("ListActiveCreditsForConsumption: %v", err)
	}
	var activeTotal int64
	for _, c := range active {
		activeTotal += c.CentsRemaining
		if c.Reason == "expired" {
			t.Errorf("expired credit is consumable: %+v", c)
		}
	}
	if activeTotal != 800 {
		t.Errorf("active credit total = %d, want 800 (500 + 300; the 900 is expired)", activeTotal)
	}

	const invoice = "in_conformance_1"
	res, err := fx.Store.ConsumeAccountCredit(fx.Ctx, state.ConsumeAccountCreditParams{
		AccountID:         fx.Account.ID,
		TargetCents:       600,
		Provider:          "stripe",
		ProviderInvoiceID: invoice,
		InvoiceID:         invoice,
		Reason:            "conformance",
		Actor:             "apid",
	})
	if err != nil {
		t.Fatalf("ConsumeAccountCredit: %v", err)
	}
	if res.ConsumedCents != 600 {
		t.Errorf("ConsumedCents = %d, want 600", res.ConsumedCents)
	}
	if res.RemainingCreditsCents != 200 {
		t.Errorf("RemainingCreditsCents = %d, want 200 (800 - 600)", res.RemainingCreditsCents)
	}
	if res.AlreadyConsumedForInvoice {
		t.Error("first consumption reported AlreadyConsumedForInvoice")
	}

	// Replaying the same provider invoice must not deduct a second time.
	//
	// The contract is deliberately NOT "ConsumedCents == 0" on replay: the
	// per-(invoice, credit) partial unique index on credit_ledger blocks
	// the second deduction, and the reducer then re-derives ConsumedCents
	// from the existing ledger rows so an operator inspecting either call
	// sees the same total. The money property is the BALANCE, so that is
	// what this asserts.
	again, err := fx.Store.ConsumeAccountCredit(fx.Ctx, state.ConsumeAccountCreditParams{
		AccountID:         fx.Account.ID,
		TargetCents:       600,
		Provider:          "stripe",
		ProviderInvoiceID: invoice,
		InvoiceID:         invoice,
		Reason:            "conformance-replay",
		Actor:             "apid",
	})
	if err != nil {
		t.Fatalf("ConsumeAccountCredit(replay): %v", err)
	}
	if !again.AlreadyConsumedForInvoice {
		t.Error("replaying the same provider invoice was not reported as already consumed")
	}
	if again.ConsumedCents != res.ConsumedCents {
		t.Errorf("replay ConsumedCents = %d, want %d (re-derived from the ledger so both callers see one total)",
			again.ConsumedCents, res.ConsumedCents)
	}

	post, err := fx.Store.ListActiveCreditsForConsumption(fx.Ctx, fx.Account.ID)
	if err != nil {
		t.Fatalf("ListActiveCreditsForConsumption(post): %v", err)
	}
	var postTotal int64
	for _, c := range post {
		postTotal += c.CentsRemaining
	}
	if postTotal != 200 {
		t.Errorf("active total after the replay = %d, want 200 — the duplicate invoice deducted real money a second time", postTotal)
	}
	if again.RemainingCreditsCents != 200 {
		t.Errorf("replay RemainingCreditsCents = %d, want 200", again.RemainingCreditsCents)
	}
}

// testOverageCap pins the three-way distinction the reader's (cents, ok)
// shape exists for: no cap at all, a cap of exactly zero meaning "no
// overage allowed", and a positive cap. A store that collapses SQL NULL
// into a Go zero would report "no overage allowed" for an account that
// never set a cap, and stop billing that should happen.
func testOverageCap(t *testing.T, fx *Fixture) {
	// An unset cap reads as the plan's effective cap: none on Free, the
	// plan's self-service ceiling on a paid plan (ADR-20261105120000).
	unsetCents, unsetOK := state.EffectiveOverageCapCents(fx.Account.Plan, nil)
	if cents, ok, err := fx.Store.GetAccountOverageCapCents(fx.Ctx, fx.Account.ID); err != nil {
		t.Fatalf("GetAccountOverageCapCents(unset): %v", err)
	} else if ok != unsetOK || (ok && cents != unsetCents) {
		t.Errorf("a fresh account reported (%d, %v); want the plan's effective cap (%d, %v)", cents, ok, unsetCents, unsetOK)
	}

	zero := int64(0)
	if err := fx.Store.UpdateAccountOverageCapCents(fx.Ctx, fx.Account.ID, &zero); err != nil {
		t.Fatalf("UpdateAccountOverageCapCents(0): %v", err)
	}
	cents, ok, err := fx.Store.GetAccountOverageCapCents(fx.Ctx, fx.Account.ID)
	if err != nil {
		t.Fatalf("GetAccountOverageCapCents(0): %v", err)
	}
	if !ok || cents != 0 {
		t.Errorf("cap of 0 read back as (%d, %v), want (0, true) — 0 means no overage allowed and must not read as unset", cents, ok)
	}

	fifty := int64(5000)
	if err := fx.Store.UpdateAccountOverageCapCents(fx.Ctx, fx.Account.ID, &fifty); err != nil {
		t.Fatalf("UpdateAccountOverageCapCents(5000): %v", err)
	}
	if cents, ok, err := fx.Store.GetAccountOverageCapCents(fx.Ctx, fx.Account.ID); err != nil {
		t.Fatalf("GetAccountOverageCapCents(5000): %v", err)
	} else if !ok || cents != 5000 {
		t.Errorf("cap read back as (%d, %v), want (5000, true)", cents, ok)
	}

	if err := fx.Store.UpdateAccountOverageCapCents(fx.Ctx, fx.Account.ID, nil); err != nil {
		t.Fatalf("UpdateAccountOverageCapCents(nil): %v", err)
	}
	if cents, ok, err := fx.Store.GetAccountOverageCapCents(fx.Ctx, fx.Account.ID); err != nil {
		t.Fatalf("GetAccountOverageCapCents(cleared): %v", err)
	} else if ok != unsetOK || (ok && cents != unsetCents) {
		t.Errorf("cleared cap read back as (%d, %v); want the plan's effective cap (%d, %v)", cents, ok, unsetCents, unsetOK)
	}
}

// testCronQuota pins that the per-app cron cap trips at the limit and
// reports it as a *CronQuotaError naming the scope, limit and observed
// count. The limit is a parameter, so the case uses a tiny one rather than
// creating twenty rows.
func testCronQuota(t *testing.T, fx *Fixture) {
	limits := api.MustLimitsFor(api.PlanPro)
	limits.CronLimitPerApp = 2
	limits.CronLimitPerAccount = 100

	for i := 0; i < limits.CronLimitPerApp; i++ {
		if _, err := fx.Store.CreateCronIfUnderQuota(fx.Ctx, fx.App.ID, "*/5 * * * *", "/cron/"+uuid.NewString(), true, limits); err != nil {
			t.Fatalf("CreateCronIfUnderQuota(%d of %d): %v", i+1, limits.CronLimitPerApp, err)
		}
	}

	_, err := fx.Store.CreateCronIfUnderQuota(fx.Ctx, fx.App.ID, "*/5 * * * *", "/cron/"+uuid.NewString(), true, limits)
	if err == nil {
		t.Fatalf("cron %d was accepted; the per-app cap is %d", limits.CronLimitPerApp+1, limits.CronLimitPerApp)
	}
	var qe *state.CronQuotaError
	if !errors.As(err, &qe) {
		t.Fatalf("quota breach returned %v (%T), want *state.CronQuotaError", err, err)
	}
	if qe.Scope != state.CronQuotaScopeApp {
		t.Errorf("Scope = %q, want %q", qe.Scope, state.CronQuotaScopeApp)
	}
	if qe.Limit != limits.CronLimitPerApp {
		t.Errorf("Limit = %d, want %d", qe.Limit, limits.CronLimitPerApp)
	}
	if qe.Observed != limits.CronLimitPerApp {
		t.Errorf("Observed = %d, want %d", qe.Observed, limits.CronLimitPerApp)
	}
}

// testDeploymentRevisions pins the ADR-198 revision contract across both
// stores. Assertions are absolute (1, 2, 3 …), not "the two stores agree" —
// per this file's header, an agreement check would have passed while both
// implementations were identically wrong.
//
// The case deliberately covers the three properties that make `v42` a safe
// customer-facing handle:
//
//  1. revisions start at 1 and increment by 1 per deploy of the same app;
//  2. they are NOT partitioned by scope, so a preview deploy consumes a
//     number and DeploymentOrdinal keeps returning the same N that already
//     went into an issued deploy-{N}-{slug} hostname;
//  3. a second app has its own independent ladder, so revision is only ever
//     meaningful relative to one app.
func testDeploymentRevisions(t *testing.T, fx *Fixture) {
	// Seed already created one deployment for fx.App, so it holds v1.
	if fx.Deployment.Revision != 1 {
		t.Fatalf("seed deployment Revision = %d, want 1 (revisions are 1-based)", fx.Deployment.Revision)
	}

	// Two further deploys on the default scope take v2 and v3.
	second, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:rev-second", Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(second): %v", err)
	}
	if second.Revision != 2 {
		t.Errorf("second deployment Revision = %d, want 2", second.Revision)
	}

	// A preview-scope deploy shares the app's single ladder (ADR-198: the
	// counter is per-app, never per-scope, so it cannot fork away from the
	// ordinal baked into preview hostnames).
	preview, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: fx.App.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:rev-preview", Status: state.DeployPending,
		Scope: "pr-42",
	})
	if err != nil {
		t.Fatalf("CreateDeployment(preview): %v", err)
	}
	if preview.Revision != 3 {
		t.Errorf("preview-scope deployment Revision = %d, want 3 (the ladder is per-app, not per-scope)", preview.Revision)
	}

	// DeploymentOrdinal must agree with the stored revision — they are one
	// number. A divergence here means an issued preview hostname no longer
	// resolves to the row it was minted for.
	for _, want := range []struct {
		id  string
		rev int
	}{{fx.Deployment.ID, 1}, {second.ID, 2}, {preview.ID, 3}} {
		ord, err := fx.Store.DeploymentOrdinal(fx.Ctx, fx.App.ID, want.id)
		if err != nil {
			t.Fatalf("DeploymentOrdinal(%s): %v", want.id, err)
		}
		if ord != want.rev {
			t.Errorf("DeploymentOrdinal(%s) = %d, want %d (must equal the stored revision)", want.id, ord, want.rev)
		}
	}

	// DeploymentByRevision is the resolver behind `gregale rollback --to v2`.
	got, err := fx.Store.DeploymentByRevision(fx.Ctx, fx.App.ID, 2)
	if err != nil {
		t.Fatalf("DeploymentByRevision(2): %v", err)
	}
	if got.ID != second.ID {
		t.Errorf("DeploymentByRevision(2).ID = %s, want %s", got.ID, second.ID)
	}

	// Unknown and non-positive revisions are ErrNotFound, never a silent
	// fallback to some other row — a wrong row here would roll a customer
	// back to code they did not name.
	for _, rev := range []int{0, -1, 999} {
		if _, err := fx.Store.DeploymentByRevision(fx.Ctx, fx.App.ID, rev); !errors.Is(err, state.ErrNotFound) {
			t.Errorf("DeploymentByRevision(%d) error = %v, want ErrNotFound", rev, err)
		}
	}

	// A different app has its own ladder starting at 1: revision is only
	// ever meaningful relative to one app, so cross-app lookups must not
	// leak (same IDOR posture as DeploymentByID).
	limits := api.MustLimitsFor(api.PlanPro)
	otherApp, err := fx.Store.CreateAppIfUnderQuota(fx.Ctx, state.App{
		AccountID: fx.Account.ID, Slug: "rev-other-" + uuid.NewString(),
		Type: state.AppTypeApp, RAMMB: limits.RAMMB,
		MaxConcurrency: limits.MaxConcurrency, IdleTimeoutS: limits.IdleTimeoutS,
	}, limits)
	if err != nil {
		t.Fatalf("CreateAppIfUnderQuota(other): %v", err)
	}
	otherDep, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
		AppID: otherApp.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:rev-other", Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(other): %v", err)
	}
	if otherDep.Revision != 1 {
		t.Errorf("second app's first deployment Revision = %d, want 1 (per-app ladder)", otherDep.Revision)
	}
	if _, err := fx.Store.DeploymentByRevision(fx.Ctx, otherApp.ID, 2); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("DeploymentByRevision(otherApp, 2) error = %v, want ErrNotFound (fx.App's v2 must not leak)", err)
	}
}

// testCustomMetricsContract pins the ADR-202 store contract on both
// implementations.
//
// The load-bearing case is the distinct-name cap. PgStore enforces it inside
// the INSERT's WHERE clause and MemStore with a len() check, which are
// different mechanisms for the same rule — exactly the shape that diverged
// when PgStore's SQL used uppercase state literals and MemStore did not.
// Absolute expected values throughout, never "the two agree".
func testCustomMetricsContract(t *testing.T, fx *Fixture) {
	t.Helper()
	at := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)

	// A fresh app holds nothing.
	got, err := fx.Store.ListCustomMetrics(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("ListCustomMetrics on a fresh app: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("fresh app has %d custom metrics, want 0", len(got))
	}

	// Two distinct names under a cap of 2.
	if err := fx.Store.PutCustomMetric(fx.Ctx, fx.App.ID, "orders_pending", 120, at, 2); err != nil {
		t.Fatalf("put orders_pending: %v", err)
	}
	if err := fx.Store.PutCustomMetric(fx.Ctx, fx.App.ID, "docs_queued", 7.5, at, 2); err != nil {
		t.Fatalf("put docs_queued: %v", err)
	}

	// A THIRD distinct name must be rejected at the cap.
	err = fx.Store.PutCustomMetric(fx.Ctx, fx.App.ID, "third_name", 1, at, 2)
	if !errors.Is(err, state.ErrCustomMetricLimit) {
		t.Fatalf("third distinct name at cap 2 = %v, want ErrCustomMetricLimit", err)
	}

	// An EXISTING name must still be accepted at the cap: it is an upsert
	// and cannot grow the row count. Rejecting it would break an app that
	// is merely at its limit and pushing a fresh value.
	later := at.Add(time.Minute)
	if err := fx.Store.PutCustomMetric(fx.Ctx, fx.App.ID, "orders_pending", 999, later, 2); err != nil {
		t.Fatalf("re-push of an existing name at the cap: %v, want nil", err)
	}

	// Name-ordered, and the upsert replaced BOTH value and timestamp.
	got, err = fx.Store.ListCustomMetrics(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("ListCustomMetrics: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("stored metrics = %d, want 2 (the capped push must not have been stored)", len(got))
	}
	if got[0].Name != "docs_queued" || got[1].Name != "orders_pending" {
		t.Fatalf("names = [%s %s], want [docs_queued orders_pending] (name-ordered)", got[0].Name, got[1].Name)
	}
	if got[0].Value != 7.5 {
		t.Errorf("docs_queued value = %v, want 7.5 (a non-integral metric must survive)", got[0].Value)
	}
	if got[1].Value != 999 {
		t.Errorf("orders_pending value = %v, want 999 (the upsert must replace the value)", got[1].Value)
	}
	if !got[1].ObservedAt.UTC().Equal(later) {
		t.Errorf("orders_pending observed_at = %v, want %v: a stale timestamp would keep a "+
			"refreshed metric looking expired and silently drop the signal", got[1].ObservedAt.UTC(), later)
	}

	// Delete frees a slot, so a new name fits again.
	if err := fx.Store.DeleteCustomMetric(fx.Ctx, fx.App.ID, "docs_queued"); err != nil {
		t.Fatalf("delete docs_queued: %v", err)
	}
	if err := fx.Store.PutCustomMetric(fx.Ctx, fx.App.ID, "third_name", 1, at, 2); err != nil {
		t.Fatalf("put after delete freed a slot: %v, want nil", err)
	}

	// Deleting a name that does not exist is not an error: the caller's
	// intent is "this metric is gone", which is already true.
	if err := fx.Store.DeleteCustomMetric(fx.Ctx, fx.App.ID, "never_existed"); err != nil {
		t.Errorf("delete of a missing name = %v, want nil", err)
	}
}

// testCustomMetricSeriesContract pins ADR-20261108160000 slice C on both
// stores: series aggregate into the metric row (counters summed, gauges the
// max of fresh series), deltas add per series, the caps refuse new series
// and names, a kind change drops the old series, and deleting the metric
// removes its series.
func testCustomMetricSeriesContract(t *testing.T, fx *Fixture) {
	t.Helper()
	store, ok := fx.Store.(state.CustomMetricSeriesStore)
	if !ok {
		t.Fatal("store does not implement CustomMetricSeriesStore")
	}
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	lim := state.CustomMetricSeriesLimits{Names: 2, SeriesPerMetric: 2, SeriesPerApp: 4, GaugeFreshness: 5 * time.Minute}
	put := func(name, kind, key string, value float64, delta bool, when time.Time) error {
		var labels map[string]string
		if key != "" {
			k, v, _ := strings.Cut(key, "=")
			labels = map[string]string{k: v}
		}
		return store.PutCustomMetricSeries(fx.Ctx, fx.App.ID, state.CustomMetricSeriesWrite{
			Name: name, SeriesKey: key, Labels: labels, Kind: kind, Value: value, Delta: delta, ObservedAt: when,
		}, lim)
	}
	metric := func(name string) state.CustomMetric {
		t.Helper()
		rows, err := fx.Store.ListCustomMetrics(fx.Ctx, fx.App.ID)
		if err != nil {
			t.Fatalf("ListCustomMetrics: %v", err)
		}
		for _, row := range rows {
			if row.Name == name {
				return row
			}
		}
		t.Fatalf("%s not stored", name)
		return state.CustomMetric{}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	// Counter series sum; deltas add per series.
	must(put("jobs_total", state.CustomMetricKindCounter, "queue=emails", 3, true, at))
	must(put("jobs_total", state.CustomMetricKindCounter, "queue=emails", 4, true, at.Add(time.Second)))
	must(put("jobs_total", state.CustomMetricKindCounter, "queue=billing", 10, false, at))
	if got := metric("jobs_total"); got.Value != 17 || !got.Labelled || got.Kind != state.CustomMetricKindCounter || !got.ObservedAt.UTC().Equal(at.Add(time.Second)) {
		t.Fatalf("counter aggregate = %+v, want 17 labelled at the newest series", got)
	}
	// Per-metric cap.
	if err := put("jobs_total", state.CustomMetricKindCounter, "queue=other", 1, false, at); !errors.Is(err, state.ErrCustomMetricSeriesLimit) {
		t.Fatalf("third series of a metric = %v, want ErrCustomMetricSeriesLimit", err)
	}

	// Gauge series: the max of fresh series; a stale one stops counting.
	must(put("depth", state.CustomMetricKindGauge, "queue=a", 50, false, at))
	must(put("depth", state.CustomMetricKindGauge, "queue=b", 8, false, at.Add(10*time.Minute)))
	if got := metric("depth"); got.Value != 8 {
		t.Fatalf("gauge aggregate = %v, want 8 (the 50 is stale)", got.Value)
	}
	// Per-app cap: a fifth series is refused even with room in the metric.
	lim.SeriesPerMetric = 10
	if err := put("depth", state.CustomMetricKindGauge, "queue=c", 1, false, at); !errors.Is(err, state.ErrCustomMetricSeriesLimit) {
		t.Fatalf("series beyond the app cap = %v, want ErrCustomMetricSeriesLimit", err)
	}
	lim.SeriesPerMetric = 2
	// Name cap applies to a labelled write too.
	if err := put("third_name", state.CustomMetricKindGauge, "k=v", 1, false, at); !errors.Is(err, state.ErrCustomMetricLimit) {
		t.Fatalf("third name = %v, want ErrCustomMetricLimit", err)
	}

	series, err := store.ListCustomMetricSeries(fx.Ctx, fx.App.ID)
	if err != nil || len(series) != 4 || series[0].Name != "depth" || series[0].SeriesKey != "queue=a" || series[0].Labels["queue"] != "a" {
		t.Fatalf("series = %+v, %v", series, err)
	}
	fresh, err := store.ListFreshCustomMetricSeries(fx.Ctx, at.Add(5*time.Minute), 10)
	// The stale gauge series is left out; counter series always export.
	if err != nil || len(fresh) != 3 || fresh[0].SeriesKey != "queue=b" || fresh[0].Value != 8 ||
		fresh[1].Name != "jobs_total" || fresh[2].Name != "jobs_total" {
		t.Fatalf("fresh series = %+v, %v", fresh, err)
	}

	// A kind change drops the old series.
	must(put("depth", state.CustomMetricKindCounter, "queue=a", 2, false, at.Add(11*time.Minute)))
	if got := metric("depth"); got.Value != 2 || got.Kind != state.CustomMetricKindCounter {
		t.Fatalf("after kind change = %+v", got)
	}

	// Deleting the metric deletes its series.
	must(fx.Store.DeleteCustomMetric(fx.Ctx, fx.App.ID, "jobs_total"))
	series, err = store.ListCustomMetricSeries(fx.Ctx, fx.App.ID)
	if err != nil || len(series) != 1 || series[0].Name != "depth" {
		t.Fatalf("after delete = %+v, %v", series, err)
	}
}

// testCustomMetricDeltaContract pins ADR-20261108160000 on both stores: OTLP
// deltas add to the stored value of the same kind, a kind change restarts
// it, the total never goes below zero, the newest timestamp is kept, and the
// distinct-name cap applies as for a plain push.
func testCustomMetricDeltaContract(t *testing.T, fx *Fixture) {
	t.Helper()
	deltas, ok := fx.Store.(state.CustomMetricDeltaStore)
	if !ok {
		t.Fatal("store does not implement CustomMetricDeltaStore")
	}
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	value := func(name string) state.CustomMetric {
		t.Helper()
		rows, err := fx.Store.ListCustomMetrics(fx.Ctx, fx.App.ID)
		if err != nil {
			t.Fatalf("ListCustomMetrics: %v", err)
		}
		for _, row := range rows {
			if row.Name == name {
				return row
			}
		}
		t.Fatalf("%s not stored", name)
		return state.CustomMetric{}
	}
	add := func(name, kind string, delta float64, when time.Time) error {
		return deltas.AddCustomMetricOfKind(fx.Ctx, fx.App.ID, name, kind, delta, when, 2)
	}

	if err := add("requests_total", state.CustomMetricKindCounter, 3, at); err != nil {
		t.Fatalf("first delta: %v", err)
	}
	if err := add("requests_total", state.CustomMetricKindCounter, 4, at.Add(time.Minute)); err != nil {
		t.Fatalf("second delta: %v", err)
	}
	// An older export arriving late still adds, but does not move time back.
	if err := add("requests_total", state.CustomMetricKindCounter, 1, at); err != nil {
		t.Fatalf("late delta: %v", err)
	}
	if got := value("requests_total"); got.Value != 8 || got.Kind != state.CustomMetricKindCounter || !got.ObservedAt.UTC().Equal(at.Add(time.Minute)) {
		t.Fatalf("requests_total = %+v, want counter 8 observed at the newest delta", got)
	}

	// A delta up-down counter moves a gauge and stops at zero.
	if err := add("connections", state.CustomMetricKindGauge, 2, at); err != nil {
		t.Fatalf("gauge delta: %v", err)
	}
	if err := add("connections", state.CustomMetricKindGauge, -5, at.Add(time.Second)); err != nil {
		t.Fatalf("negative gauge delta: %v", err)
	}
	if got := value("connections"); got.Value != 0 {
		t.Fatalf("connections = %v, want floored at 0", got.Value)
	}

	// The cap counts names as a plain push does.
	if err := add("third_name", state.CustomMetricKindCounter, 1, at); !errors.Is(err, state.ErrCustomMetricLimit) {
		t.Fatalf("third name at cap 2 = %v, want ErrCustomMetricLimit", err)
	}

	// A kind change restarts the total from the delta.
	if err := add("connections", state.CustomMetricKindCounter, 6, at.Add(2*time.Second)); err != nil {
		t.Fatalf("kind change: %v", err)
	}
	if got := value("connections"); got.Value != 6 || got.Kind != state.CustomMetricKindCounter {
		t.Fatalf("after kind change = %+v, want counter 6", got)
	}
}

// testScalingPolicyRoundTrip pins that a scaling policy written through the
// production PATCH path survives a read on BOTH stores, field for field.
//
// This is the gap that let ADR-194 ship inert. `targets` — the entire
// multi-signal surface — was marshalled into apps.scaling_policy and thrown
// away on every read, because UnmarshalJSON copied the decoded shape field
// by field from a hand-maintained list that nobody extended. The whole
// scaling suite stayed green through it: every trigger test builds
// state.App in memory and hands it straight to the trigger, so no test in
// the tree crossed the persistence boundary at all. UpdateApp was on
// uncovered.txt, which is precisely the condition that file's header warns
// about.
//
// Every field is set to a DISTINCTIVE non-zero value. A zero would pass
// against a store that silently dropped it, which is the failure being
// tested — and the values are absolute, not "both stores agree", because
// both stores were wrong together in #1666.
//
// The two stores prove DIFFERENT halves here, and it is worth being precise
// about which:
//
//   - MemStore holds the *ScalingPolicy pointer directly and never
//     serialises, so this case pins the STRUCT contract there: that
//     UpdateApp stores what it was given and AppByID hands it back.
//     Re-introducing the ADR-194 decoder bug does NOT fail the MemStore
//     run, which was confirmed by doing exactly that.
//   - PgStore marshals to the scaling_policy jsonb column and decodes on
//     read, so the same case pins the SERIALISATION contract there. That
//     run is where a dropped field actually surfaces, and it executes in
//     CI's `pg shard 2a` job via TestPgStoreConformance.
//
// The codec itself is separately pinned, without needing a database, by
// TestScalingPolicy_EveryFieldSurvivesJSONRoundTrip in pkg/state.
func testScalingPolicyRoundTrip(t *testing.T, fx *Fixture) {
	t.Helper()
	want := state.ScalingPolicy{
		MinInstances: 2,
		MaxInstances: 9,
		// Every metric class: per-instance rate, saturation, backlog,
		// broker-reported, and a named custom metric. A store that
		// mishandles the name on the custom entry, or drops the list,
		// fails here rather than in production.
		Targets: []state.ScalingTarget{
			{Metric: api.ScalingMetricRPS, Value: 50},
			{Metric: api.ScalingMetricCPU, Value: 70},
			{Metric: api.ScalingMetricConcurrentRequests, Value: 80},
			{Metric: api.ScalingMetricQueueDepth, Value: 5},
			{Metric: api.ScalingMetricQueueLag, Value: 500},
			{Metric: api.ScalingMetricCustom, Name: "orders_pending", Value: 100},
		},
		ScaleOutCooldownS:       7,
		ScaleInCooldownS:        77,
		ConcurrencyOverflow:     api.ConcurrencyOverflowDrop,
		MaxQueueWaitMS:          1234,
		MaxQueueDepth:           17,
		WakeMaxQueueDepth:       31,
		WakeMaxQueueWaitSeconds: 41,
		PerInstanceConcurrency:  2,
		Timezone:                "Europe/Istanbul",
		Schedules: []state.ScalingSchedule{
			{Cron: "0 8 * * 1-5", DurationS: 12 * 3600, MinInstances: 3},
			{Cron: "0 2 * * *", DurationS: 5400, MinInstances: 1},
		},
	}

	if _, err := fx.Store.UpdateApp(fx.Ctx, fx.App.ID, state.UpdateAppParams{
		ScalingPolicy:    &want,
		SetScalingPolicy: true,
	}); err != nil {
		t.Fatalf("UpdateApp with a scaling policy: %v", err)
	}

	// Read through AppByID, the same call the schedd triggers reach the
	// policy by, rather than trusting UpdateApp's return value — a store
	// could echo the input while persisting something else.
	got, err := fx.Store.AppByID(fx.Ctx, fx.App.ID)
	if err != nil {
		t.Fatalf("AppByID after writing a scaling policy: %v", err)
	}
	if got.ScalingPolicy == nil {
		t.Fatal("scaling policy is nil after a write: the whole jsonb column was dropped")
	}
	if !reflect.DeepEqual(want, *got.ScalingPolicy) {
		t.Fatalf("scaling policy did not survive the round trip.\n want: %+v\n got:  %+v\n\n"+
			"Every field of state.ScalingPolicy must be carried by BOTH policyShape structs in "+
			"types.go AND by the store's write/read path. This is how ADR-194's `targets` "+
			"shipped inert.", want, *got.ScalingPolicy)
	}

	// The effective-floor helper is what the reaper, the engine and the
	// billing sampler all read, so the schedule has to be live after the
	// round trip and not merely present in the struct. Inside the Monday
	// window: 08:00 Istanbul = 05:00Z, so 11:00Z is open and demands 3.
	inWindow := time.Date(2026, 9, 21, 11, 0, 0, 0, time.UTC)
	if floor := got.EffectiveMinInstancesAt(inWindow); floor != 3 {
		t.Errorf("EffectiveMinInstancesAt(in-window) = %d, want 3: the schedule survived the "+
			"round trip as data but does not drive the floor", floor)
	}
	// Outside every window the static min_instances applies.
	outOfWindow := time.Date(2026, 9, 21, 22, 0, 0, 0, time.UTC)
	if floor := got.EffectiveMinInstancesAt(outOfWindow); floor != 2 {
		t.Errorf("EffectiveMinInstancesAt(out-of-window) = %d, want 2 (the static floor)", floor)
	}

	// A named custom target must keep its name: the name is what selects
	// WHICH pushed metric the trigger reads, so losing it silently
	// disconnects the app from its own signal.
	value, ok := got.ScalingPolicy.TargetFor(api.ScalingMetricCustom)
	if !ok || value != 100 {
		t.Errorf("TargetFor(custom) = (%v, %v), want (100, true)", value, ok)
	}
	var customName string
	for _, target := range got.ScalingPolicy.EffectiveTargets() {
		if target.Metric == api.ScalingMetricCustom {
			customName = target.Name
		}
	}
	if customName != "orders_pending" {
		t.Errorf("custom target name = %q, want \"orders_pending\": the trigger looks the "+
			"pushed metric up by name, so an empty one reads as no signal", customName)
	}
}
