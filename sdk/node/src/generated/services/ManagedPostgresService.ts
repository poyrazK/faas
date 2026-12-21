/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppPostgresBindingList } from '../models/AppPostgresBindingList.js';
import type { AppTaskResponse } from '../models/AppTaskResponse.js';
import type { CancelManagedPostgresQueryRequest } from '../models/CancelManagedPostgresQueryRequest.js';
import type { ChangeManagedPostgresComputePolicyRequest } from '../models/ChangeManagedPostgresComputePolicyRequest.js';
import type { CreateDataAPIContractTaskRequest } from '../models/CreateDataAPIContractTaskRequest.js';
import type { CreateManagedPostgresBindingRequest } from '../models/CreateManagedPostgresBindingRequest.js';
import type { CreateManagedPostgresDatabaseRequest } from '../models/CreateManagedPostgresDatabaseRequest.js';
import type { CreateManagedPostgresMaskedBranchRequest } from '../models/CreateManagedPostgresMaskedBranchRequest.js';
import type { CreatePostgresDatabaseTaskRequest } from '../models/CreatePostgresDatabaseTaskRequest.js';
import type { DataAPIChangeEventBatch } from '../models/DataAPIChangeEventBatch.js';
import type { DataAPIChangeEventBatchResponse } from '../models/DataAPIChangeEventBatchResponse.js';
import type { DataAPIChangeHookReport } from '../models/DataAPIChangeHookReport.js';
import type { DataAPIConnectionBudgets } from '../models/DataAPIConnectionBudgets.js';
import type { DataAPIEmbeddingReport } from '../models/DataAPIEmbeddingReport.js';
import type { DataAPIMCPAgentScope } from '../models/DataAPIMCPAgentScope.js';
import type { DataAPIMCPAgentScopeRequest } from '../models/DataAPIMCPAgentScopeRequest.js';
import type { DataAPIMCPAgentsModeRequest } from '../models/DataAPIMCPAgentsModeRequest.js';
import type { DataAPIMCPAgentsResponse } from '../models/DataAPIMCPAgentsResponse.js';
import type { DataAPIMCPRequest } from '../models/DataAPIMCPRequest.js';
import type { DataAPIMCPResponse } from '../models/DataAPIMCPResponse.js';
import type { DataAPIMCPSettingsRequest } from '../models/DataAPIMCPSettingsRequest.js';
import type { DataAPIMCPSettingsResponse } from '../models/DataAPIMCPSettingsResponse.js';
import type { DataAPIPoolEvidence } from '../models/DataAPIPoolEvidence.js';
import type { DataAPIRuntime } from '../models/DataAPIRuntime.js';
import type { DataAPIRuntimeConnectionReport } from '../models/DataAPIRuntimeConnectionReport.js';
import type { DataAPIStatus } from '../models/DataAPIStatus.js';
import type { DataAPIUsage } from '../models/DataAPIUsage.js';
import type { DataAPIUsageReport } from '../models/DataAPIUsageReport.js';
import type { DataAPIUsageReportResponse } from '../models/DataAPIUsageReportResponse.js';
import type { LabelChange } from '../models/LabelChange.js';
import type { LabelsResponse } from '../models/LabelsResponse.js';
import type { ManagedPostgresActivity } from '../models/ManagedPostgresActivity.js';
import type { ManagedPostgresAutoGrowStatus } from '../models/ManagedPostgresAutoGrowStatus.js';
import type { ManagedPostgresAutovacuum } from '../models/ManagedPostgresAutovacuum.js';
import type { ManagedPostgresBackupCheck } from '../models/ManagedPostgresBackupCheck.js';
import type { ManagedPostgresBackupRefresh } from '../models/ManagedPostgresBackupRefresh.js';
import type { ManagedPostgresBackupRefreshPlan } from '../models/ManagedPostgresBackupRefreshPlan.js';
import type { ManagedPostgresBackupSchedule } from '../models/ManagedPostgresBackupSchedule.js';
import type { ManagedPostgresBackupVerification } from '../models/ManagedPostgresBackupVerification.js';
import type { ManagedPostgresBackupVerificationRequest } from '../models/ManagedPostgresBackupVerificationRequest.js';
import type { ManagedPostgresBackupVerificationStatus } from '../models/ManagedPostgresBackupVerificationStatus.js';
import type { ManagedPostgresBinding } from '../models/ManagedPostgresBinding.js';
import type { ManagedPostgresBindingList } from '../models/ManagedPostgresBindingList.js';
import type { ManagedPostgresBindingTimeouts } from '../models/ManagedPostgresBindingTimeouts.js';
import type { ManagedPostgresCapabilities } from '../models/ManagedPostgresCapabilities.js';
import type { ManagedPostgresComputePolicyChange } from '../models/ManagedPostgresComputePolicyChange.js';
import type { ManagedPostgresConnectionBudget } from '../models/ManagedPostgresConnectionBudget.js';
import type { ManagedPostgresCustomRole } from '../models/ManagedPostgresCustomRole.js';
import type { ManagedPostgresCustomRoleList } from '../models/ManagedPostgresCustomRoleList.js';
import type { ManagedPostgresCutover } from '../models/ManagedPostgresCutover.js';
import type { ManagedPostgresCutoverPreflight } from '../models/ManagedPostgresCutoverPreflight.js';
import type { ManagedPostgresDatabase } from '../models/ManagedPostgresDatabase.js';
import type { ManagedPostgresDatabaseList } from '../models/ManagedPostgresDatabaseList.js';
import type { ManagedPostgresDiagnostics } from '../models/ManagedPostgresDiagnostics.js';
import type { ManagedPostgresErrorHistory } from '../models/ManagedPostgresErrorHistory.js';
import type { ManagedPostgresExport } from '../models/ManagedPostgresExport.js';
import type { ManagedPostgresExportManifest } from '../models/ManagedPostgresExportManifest.js';
import type { ManagedPostgresExportRequest } from '../models/ManagedPostgresExportRequest.js';
import type { ManagedPostgresExtensions } from '../models/ManagedPostgresExtensions.js';
import type { ManagedPostgresImportRequest } from '../models/ManagedPostgresImportRequest.js';
import type { ManagedPostgresImportSource } from '../models/ManagedPostgresImportSource.js';
import type { ManagedPostgresImportStatus } from '../models/ManagedPostgresImportStatus.js';
import type { ManagedPostgresMaintenanceStatus } from '../models/ManagedPostgresMaintenanceStatus.js';
import type { ManagedPostgresMigrationCheck } from '../models/ManagedPostgresMigrationCheck.js';
import type { ManagedPostgresMigrationProgress } from '../models/ManagedPostgresMigrationProgress.js';
import type { ManagedPostgresMigrationVerifyRequest } from '../models/ManagedPostgresMigrationVerifyRequest.js';
import type { ManagedPostgresOverage } from '../models/ManagedPostgresOverage.js';
import type { ManagedPostgresOverageRequest } from '../models/ManagedPostgresOverageRequest.js';
import type { ManagedPostgresQueryCancellation } from '../models/ManagedPostgresQueryCancellation.js';
import type { ManagedPostgresQueryInsights } from '../models/ManagedPostgresQueryInsights.js';
import type { ManagedPostgresQueryRequest } from '../models/ManagedPostgresQueryRequest.js';
import type { ManagedPostgresQueryResponse } from '../models/ManagedPostgresQueryResponse.js';
import type { ManagedPostgresRecoveryAlertPolicy } from '../models/ManagedPostgresRecoveryAlertPolicy.js';
import type { ManagedPostgresRecoveryAlerts } from '../models/ManagedPostgresRecoveryAlerts.js';
import type { ManagedPostgresRecoveryBrief } from '../models/ManagedPostgresRecoveryBrief.js';
import type { ManagedPostgresRecoveryReport } from '../models/ManagedPostgresRecoveryReport.js';
import type { ManagedPostgresResize } from '../models/ManagedPostgresResize.js';
import type { ManagedPostgresRestoreCheck } from '../models/ManagedPostgresRestoreCheck.js';
import type { ManagedPostgresRestoreDrill } from '../models/ManagedPostgresRestoreDrill.js';
import type { ManagedPostgresRestoreDrillCheck } from '../models/ManagedPostgresRestoreDrillCheck.js';
import type { ManagedPostgresRestoreDrillList } from '../models/ManagedPostgresRestoreDrillList.js';
import type { ManagedPostgresRestoreDrillPlan } from '../models/ManagedPostgresRestoreDrillPlan.js';
import type { ManagedPostgresRestoreDrillRun } from '../models/ManagedPostgresRestoreDrillRun.js';
import type { ManagedPostgresRestoreDrillSchedule } from '../models/ManagedPostgresRestoreDrillSchedule.js';
import type { ManagedPostgresSessions } from '../models/ManagedPostgresSessions.js';
import type { ManagedPostgresSuspendTimeout } from '../models/ManagedPostgresSuspendTimeout.js';
import type { ManagedPostgresTableHealth } from '../models/ManagedPostgresTableHealth.js';
import type { ManagedPostgresUpgradeRehearsal } from '../models/ManagedPostgresUpgradeRehearsal.js';
import type { ManagedPostgresUsageResponse } from '../models/ManagedPostgresUsageResponse.js';
import type { ManagedPostgresWakeWithApp } from '../models/ManagedPostgresWakeWithApp.js';
import type { PostgresAppRehearsal } from '../models/PostgresAppRehearsal.js';
import type { PostgresAppRehearsalAdmission } from '../models/PostgresAppRehearsalAdmission.js';
import type { PostgresAppRehearsalCheck } from '../models/PostgresAppRehearsalCheck.js';
import type { PostgresAppRehearsalProbe } from '../models/PostgresAppRehearsalProbe.js';
import type { PostgresDatabaseTask } from '../models/PostgresDatabaseTask.js';
import type { PostgresMigrationPullRequest } from '../models/PostgresMigrationPullRequest.js';
import type { PostgresMigrationRehearsal } from '../models/PostgresMigrationRehearsal.js';
import type { PostgresMigrationRehearsalRequest } from '../models/PostgresMigrationRehearsalRequest.js';
import type { PrepareManagedPostgresCutoverRequest } from '../models/PrepareManagedPostgresCutoverRequest.js';
import type { PreviewManagedPostgresRestoreDrillScheduleUpdateRequest } from '../models/PreviewManagedPostgresRestoreDrillScheduleUpdateRequest.js';
import type { Problem } from '../models/Problem.js';
import type { PutManagedPostgresCustomRoleRequest } from '../models/PutManagedPostgresCustomRoleRequest.js';
import type { RequestManagedPostgresRestoreDrill } from '../models/RequestManagedPostgresRestoreDrill.js';
import type { RequestManagedPostgresUpgradeRehearsal } from '../models/RequestManagedPostgresUpgradeRehearsal.js';
import type { ResizeManagedPostgresDatabaseRequest } from '../models/ResizeManagedPostgresDatabaseRequest.js';
import type { ResourceStatus } from '../models/ResourceStatus.js';
import type { RestoreManagedPostgresDatabaseRequest } from '../models/RestoreManagedPostgresDatabaseRequest.js';
import type { RunManagedPostgresRestoreDrillScheduleRequest } from '../models/RunManagedPostgresRestoreDrillScheduleRequest.js';
import type { SetManagedPostgresAutoGrowRequest } from '../models/SetManagedPostgresAutoGrowRequest.js';
import type { SetManagedPostgresAutovacuumRequest } from '../models/SetManagedPostgresAutovacuumRequest.js';
import type { SetManagedPostgresBackupScheduleRequest } from '../models/SetManagedPostgresBackupScheduleRequest.js';
import type { SetManagedPostgresBindingTimeoutsRequest } from '../models/SetManagedPostgresBindingTimeoutsRequest.js';
import type { SetManagedPostgresErrorHistoryRequest } from '../models/SetManagedPostgresErrorHistoryRequest.js';
import type { SetManagedPostgresMaintenanceRequest } from '../models/SetManagedPostgresMaintenanceRequest.js';
import type { SetManagedPostgresQueryInsightsRequest } from '../models/SetManagedPostgresQueryInsightsRequest.js';
import type { SetManagedPostgresRecoveryRegionRequest } from '../models/SetManagedPostgresRecoveryRegionRequest.js';
import type { SetManagedPostgresRestoreDrillScheduleRequest } from '../models/SetManagedPostgresRestoreDrillScheduleRequest.js';
import type { SetManagedPostgresSuspendTimeoutRequest } from '../models/SetManagedPostgresSuspendTimeoutRequest.js';
import type { SetManagedPostgresWakeWithAppRequest } from '../models/SetManagedPostgresWakeWithAppRequest.js';
import type { StartManagedPostgresBackupRefreshRequest } from '../models/StartManagedPostgresBackupRefreshRequest.js';
import type { StartManagedPostgresRestoreDrillRequest } from '../models/StartManagedPostgresRestoreDrillRequest.js';
import type { StartPostgresAppRehearsalRequest } from '../models/StartPostgresAppRehearsalRequest.js';
import type { UpdateManagedPostgresRestoreDrillScheduleRequest } from '../models/UpdateManagedPostgresRestoreDrillScheduleRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class ManagedPostgresService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Show plan and region PostgreSQL feature support
   * Returns configured provider-neutral support after plan limits without provider calls. provisioning_enabled includes qualification and canary gates. Current usage, budget, and quota admission are checked separately at reservation. Existing databases remain pinned to their original backend.
   * @returns ManagedPostgresCapabilities Effective regional capability contract
   * @returns Problem Authentication or capability lookup error
   * @throws ApiError
   */
  public static getManagedPostgresCapabilities({
    region,
  }: {
    /**
     * Portable region name; defaults to the configured region.
     */
    region?: string,
  }): CancelablePromise<ManagedPostgresCapabilities | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/capabilities',
      query: {
        'region': region,
      },
    });
  }
  /**
   * Show whether compute overage is on
   * With overage on, a paid account's managed PostgreSQL databases keep running past the plan's monthly compute allowance until the ceiling, twice the allowance, and are then suspended. Off is the default; the databases are then suspended at the allowance. A cap never deletes a database.
   * @returns ManagedPostgresOverage The account's overage setting and compute ceiling
   * @returns Problem Authentication, plan or capability error
   * @throws ApiError
   */
  public static getManagedPostgresOverage(): CancelablePromise<ManagedPostgresOverage | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/overage',
    });
  }
  /**
   * Turn compute overage on or off
   * Paid plans only; Free stops at its allowance and answers 403 managed_postgres_not_in_plan. Turning overage off while past the allowance suspends the databases at the next cap sweep. Compute above the allowance is not billed until managed PostgreSQL has invoicing.
   * @returns ManagedPostgresOverage The new overage setting and compute ceiling
   * @returns Problem Validation, authentication, plan or capability error
   * @throws ApiError
   */
  public static setManagedPostgresOverage({
    requestBody,
  }: {
    requestBody: ManagedPostgresOverageRequest,
  }): CancelablePromise<ManagedPostgresOverage | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/overage',
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read the personal account PostgreSQL recovery report
   * Reports recorded restore drill evidence and schedule blockers for the authorized managed PostgreSQL inventory. Requires managed PostgreSQL read permission.
   * @returns ManagedPostgresRecoveryReport Recovery report sorted with databases needing attention first
   * @returns Problem Inventory access or freshness limit validation failed
   * @throws ApiError
   */
  public static getManagedPostgresRecoveryReport({
    maxAge = '7d',
  }: {
    /**
     * Maximum age of passing drill evidence, given as a positive duration or whole days such as 7d.
     */
    maxAge?: string,
  }): CancelablePromise<ManagedPostgresRecoveryReport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/recovery',
      query: {
        'max_age': maxAge,
      },
    });
  }
  /**
   * List managed PostgreSQL databases
   * @returns ManagedPostgresDatabaseList Account databases
   * @returns Problem Authentication or database listing error
   * @throws ApiError
   */
  public static listManagedPostgresDatabases(): CancelablePromise<ManagedPostgresDatabaseList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases',
    });
  }
  /**
   * Create a managed PostgreSQL database
   * @returns Problem Invalid request, plan limit, or provider unavailable
   * @returns ManagedPostgresDatabase Database accepted or ready
   * @throws ApiError
   */
  public static createManagedPostgresDatabase({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: CreateManagedPostgresDatabaseRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresDatabase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Set and remove a database's labels.
   * Preview (resource-labels capability). Sets and removes labels in one
   * atomic write and returns every label the database carries after it, with
   * the same rules, codes and audit event as PATCH /v1/apps/{slug}/labels.
   * Requires postgres:manage or admin scope and MFA. While the capability is on,
   * GET /v1/postgres/databases and GET /v1/postgres/databases/{id} include labels, and GET /v1/postgres/databases
   * takes ?selector=, a Kubernetes label selector.
   *
   * @returns LabelsResponse The database's labels after the write.
   * @returns Problem An invalid change, missing sign-in, scope or MFA, a database this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static updateManagedPostgresDatabaseLabels({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: LabelChange,
  }): CancelablePromise<LabelsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/postgres/databases/{id}/labels',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get managed PostgreSQL database status
   * Reads the database catalog and, when available, observes provider restore retention without waking compute.
   * @returns ManagedPostgresDatabase Database status without provider credentials
   * @returns Problem Authentication or database status error
   * @throws ApiError
   */
  public static getManagedPostgresDatabase({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresDatabase | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Delete a managed PostgreSQL database
   * A ready database is kept for 7 days with its compute stopped and its connections refused, and can be undeleted until restorable_until. It still counts toward the plan's database limit and keeps its name until it is purged. Any other database, or a delete with purge=true, is deleted at once. Bindings and restore dependencies must be removed first.
   * @returns ManagedPostgresDatabase Database deletion status
   * @returns Problem Authentication or database deletion error
   * @throws ApiError
   */
  public static deleteManagedPostgresDatabase({
    id,
    idempotencyKey,
    purge = false,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * true deletes the database at once, including one already scheduled for deletion. It cannot be undone.
     */
    purge?: boolean,
  }): CancelablePromise<ManagedPostgresDatabase | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/postgres/databases/{id}',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'purge': purge,
      },
    });
  }
  /**
   * List a database's custom roles.
   * Beta (postgres-custom-roles capability). The
   * NOLOGIN group roles declared on the database, with the access modes
   * whose logins may SET ROLE to each, the roles each is a member of, the
   * access modes whose logins start every session as it, and whether it
   * is applied (state ready) yet. Requires postgres read scope and MFA.
   *
   * @returns ManagedPostgresCustomRoleList The database's custom roles.
   * @returns Problem Missing sign-in, scope or MFA, a database this account does not own, managed databases not configured, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static listManagedPostgresCustomRoles({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresCustomRoleList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/roles',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Declare or replace a custom role.
   * Beta (postgres-custom-roles capability). Creates
   * the NOLOGIN role on the database, or corrects it to this declaration,
   * and grants it, SET only, to the database's logins of the granted
   * access modes, including logins issued later. The role and the
   * read_write logins can run the schema owner's functions in public.
   * bypass_rls is refused on a database with Data
   * API or Auth. Hobby and above; at most 16 roles per database. Requires
   * postgres manage scope, MFA and a verified email. Answers 200 when the
   * role is already applied and 202 while it is being applied.
   *
   * @returns ManagedPostgresCustomRole The role, applied.
   * @returns Problem An invalid declaration, a plan without custom roles, the role limit, a BYPASSRLS conflict with Data API or Auth, another default role for the access mode, a backend without custom roles, missing sign-in, scope, MFA or verified email, a database this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static putManagedPostgresCustomRole({
    id,
    name,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * The role name: a lowercase letter or underscore, then at most 62 lowercase letters, digits and underscores. Names starting with gregale, pg_, neon, cloudsql, rds, azure, supabase or cron_, and PostgreSQL's reserved role names, are refused.
     */
    name: string,
    requestBody: PutManagedPostgresCustomRoleRequest,
  }): CancelablePromise<ManagedPostgresCustomRole | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/roles/{name}',
      path: {
        'id': id,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Drop a custom role.
   * Beta (postgres-custom-roles capability). Marks the role deleting;
   * the platform then hands what it owns to the schema owner, removes its
   * grants and drops it. Requires postgres manage scope and MFA.
   *
   * @returns Problem An unknown role, missing sign-in, scope or MFA, a database this account does not own, the capability turned off, or the rate limit.
   * @returns ManagedPostgresCustomRole The role, deleting.
   * @throws ApiError
   */
  public static deleteManagedPostgresCustomRole({
    id,
    name,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * The role name: a lowercase letter or underscore, then at most 62 lowercase letters, digits and underscores. Names starting with gregale, pg_, neon, cloudsql, rds, azure, supabase or cron_, and PostgreSQL's reserved role names, are refused.
     */
    name: string,
  }): CancelablePromise<Problem | ManagedPostgresCustomRole> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/postgres/databases/{id}/roles/{name}',
      path: {
        'id': id,
        'name': name,
      },
    });
  }
  /**
   * Read a managed database's conditions.
   * Preview (resource-conditions capability). The database's Ready,
   * Progressing and Degraded conditions, mapped from the response
   * GET /v1/postgres/databases/{id} returns, cached health included, and
   * never stored. Ready follows the lifecycle state; a database whose
   * compute scaled to zero is Ready=True with reason suspended. Failed,
   * deleting and deleted databases report terminal conditions.
   * Reading this endpoint leaves parked databases asleep.
   * Cache-Control no-store.
   *
   * @returns ResourceStatus The managed database's conditions.
   * @returns Problem Missing sign-in, database read scope or MFA, a database this account does not own, managed databases not configured, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static getManagedPostgresDatabaseStatus({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ResourceStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/status',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Run one read-only SQL statement.
   * Requires the data:read scope (or admin) and MFA.
   * Runs one statement as the database's agent
   * query login, a read-only login that reads the public schema, inside
   * a READ ONLY transaction with a 5 s statement timeout and a 1 s lock
   * timeout, then rolls back. Returns at most max_rows rows (default
   * 100, at most 1000) and 1 MiB of values, each in its PostgreSQL text
   * form or null; truncated is true when a cap stopped reading. One
   * query per database runs at a time. A suspended database wakes and
   * its compute is billed as usage. The SQL and rows are never logged;
   * the audit log records a SHA-256 of the statement. Cache-Control
   * no-store.
   *
   * @returns ManagedPostgresQueryResponse The rows read.
   * @returns Problem Missing sign-in, data:read scope or MFA, a database this account does not own, an invalid request, managed databases not configured, or the rate limit.
   * @throws ApiError
   */
  public static queryManagedPostgresDatabase({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresQueryRequest,
  }): CancelablePromise<ManagedPostgresQueryResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/query',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `The database is not ready, or another query of it is running.`,
        422: `PostgreSQL refused or failed the statement (postgres_query_failed); the detail carries its message and SQLSTATE.`,
        501: `The database's backend cannot run queries (postgres_query_unsupported).`,
      },
    });
  }
  /**
   * Read a bounded snapshot of public PostgreSQL schema metadata.
   * Requires data:read (or admin) and MFA. Runs one fixed read-only
   * catalog statement that returns relations, columns, primary keys,
   * and indexes in the public schema. Reading may wake a suspended
   * database and create or refresh its read-only query identity.
   * Clients must treat truncated results as incomplete. The
   * kind, relation, name, and definition columns identify each object.
   * A schema row may appear in any position and confirms public exists.
   * Cache-Control no-store.
   *
   * @returns ManagedPostgresQueryResponse Bounded schema catalog rows.
   * @returns Problem Insufficient access, unavailable database, unsupported backend or rate limit.
   * @throws ApiError
   */
  public static getManagedPostgresSchema({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresQueryResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/schema',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Run SQL on a database no app is bound to, as a database task.
   * Requires the data:read scope (or admin) and MFA; write mode also
   * requires postgres:manage. Admits a database task: the script runs
   * in a task VM that belongs to
   * the database, as a per-task platform login, and its results stream
   * back over the attach session. The request names only the script's
   * SHA-256 and size; the script itself travels over the session.
   * Refused with postgres_database_bound once any app is bound to the
   * database, with postgres_database_not_ready unless the database is
   * ready, with postgres_database_task_active while another task of
   * it is in progress, and with postgres_database_task_unsupported (501)
   * when the database's backend cannot issue the task's login. Each task
   * issues that login again with a new password, turned off when the task
   * ends. Write mode also requires a verified email. The audit log records the script's SHA-256
   * and size, never its text. Cache-Control no-store: the attach token
   * is shown once.
   *
   * @returns Problem Missing sign-in, scope or MFA, a database the caller cannot reach, an invalid request, database tasks not enabled, a backend that cannot issue the task's login (postgres_database_task_unsupported, 501), managed PostgreSQL unavailable, or the rate limit.
   * @returns PostgresDatabaseTask The admitted database task with its one-time attach credential.
   * @throws ApiError
   */
  public static createPostgresDatabaseTask({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CreatePostgresDatabaseTaskRequest,
  }): CancelablePromise<Problem | PostgresDatabaseTask> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/tasks',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `An app is bound to the database (postgres_database_bound), the database is not ready (postgres_database_not_ready), or another task of it is in progress (postgres_database_task_active).`,
      },
    });
  }
  /**
   * Read one database task.
   * Requires the postgres:read scope (or admin) and MFA. Returns the task's status and outcome, never its script, rows or attach credential.
   * @returns PostgresDatabaseTask The database task's status and outcome.
   * @returns Problem Missing sign-in, scope or MFA, no such database task, database tasks not enabled, or the rate limit.
   * @throws ApiError
   */
  public static getPostgresDatabaseTask({
    id,
    taskId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * The database task's identifier, from the response that admitted it.
     */
    taskId: string,
  }): CancelablePromise<PostgresDatabaseTask | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/tasks/{task_id}',
      path: {
        'id': id,
        'task_id': taskId,
      },
    });
  }
  /**
   * Inspect public-schema metadata for a Data API connection.
   * Requires data:read (or admin) and MFA. Runs a fixed catalog-only
   * statement as the provider-managed read-only query identity, in a
   * bounded read-only transaction. No request body, customer table rows,
   * SQL expressions or credentials are returned. The query identity may
   * be created or refreshed and a suspended database can wake. Results
   * describe that identity, not a future Data API binding. At most 1000
   * rows and 1 MiB of values are returned; truncated marks partial results.
   * Cache-Control no-store.
   *
   * @returns ManagedPostgresQueryResponse Bounded public-schema catalog metadata.
   * @returns Problem Invalid request, unavailable database, insufficient access, unsupported backend or rate limit.
   * @throws ApiError
   */
  public static previewManagedPostgresDataApiCatalog({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresQueryResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/data-api-catalog-preview',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Undelete a managed PostgreSQL database
   * Returns a database whose delete is scheduled to ready, with its data, spec and restore history, while restorable_until is in the future. The plan must still allow the database's spec. After the window the database is gone and the request returns 404.
   * @returns ManagedPostgresDatabase Database returned to ready
   * @returns Problem Window ended, database not scheduled for deletion, plan limit, or provider error
   * @throws ApiError
   */
  public static undeleteManagedPostgresDatabase({
    id,
    idempotencyKey,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedPostgresDatabase | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/undelete',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
    });
  }
  /**
   * Stage a managed PostgreSQL restore cutover
   * Requires managed PostgreSQL manage scope and a verified email. Stages all
   * source bindings for one app and scope on a ready restore target. Pins both
   * databases and the source bindings. Credentials remain unpublished;
   * workloads continue using the source. No activation is performed.
   *
   * @returns Problem Authentication, invalid restore target, conflict, or provider unavailable
   * @returns ManagedPostgresCutover Durable preparation status; Cache-Control no-store
   * @throws ApiError
   */
  public static prepareManagedPostgresCutover({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: PrepareManagedPostgresCutoverRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresCutover> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/cutovers',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read managed PostgreSQL cutover status
   * Requires managed PostgreSQL read scope. Verification freshness expires after five minutes and does not authorize activation.
   * @returns ManagedPostgresCutover Safe cutover metadata; Cache-Control no-store
   * @returns Problem Authentication or cutover status error
   * @throws ApiError
   */
  public static getManagedPostgresCutover({
    id,
  }: {
    /**
     * Gregale managed PostgreSQL cutover UUID.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresCutover | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/cutovers/{id}',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Verify a managed PostgreSQL cutover
   * Requires managed PostgreSQL manage scope. Queue read-only SQL authentication and ACL checks from the control plane against each staged target credential. Repeating after verification starts a fresh batch. This does not test application VM reachability or change bindings.
   * @returns Problem Authentication, state conflict, or cutover error
   * @returns ManagedPostgresCutover Durable verify status; Cache-Control no-store
   * @throws ApiError
   */
  public static verifyManagedPostgresCutover({
    id,
    idempotencyKey,
  }: {
    /**
     * Gregale managed PostgreSQL cutover UUID.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresCutover> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/cutovers/{id}/verify',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
    });
  }
  /**
   * Queue a restore activation preflight
   * Requires managed PostgreSQL manage scope and verified email. Durably
   * queues catalog inspection, including while provider provisioning is
   * disabled. Concurrent pending requests keep the revision; requesting a
   * completed check starts a new revision. Does not fence admissions, call
   * a provider, publish bindings or resume workloads. Activation remains
   * disabled. Idempotency replay returns the original response; poll GET
   * for latest progress. Cancelling or cancelled cutovers conflict.
   *
   * @returns Problem Authentication, state conflict or cutover error
   * @returns ManagedPostgresCutoverPreflight Durable preflight request; Cache-Control no-store
   * @throws ApiError
   */
  public static requestManagedPostgresCutoverPreflight({
    id,
    idempotencyKey,
  }: {
    /**
     * Gregale managed PostgreSQL cutover UUID.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresCutoverPreflight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/cutovers/{id}/preflight',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
    });
  }
  /**
   * Read restore activation preflight findings
   * Requires managed PostgreSQL read scope. Findings describe a historical
   * catalog snapshot. Positive fields remain historical when stale is true.
   * Staleness is recomputed for expiry, cutover changes and cancellation.
   * Even fresh findings never authorize activation or prove writer isolation.
   * Returns 404 if no preflight has been requested.
   *
   * @returns ManagedPostgresCutoverPreflight Durable preflight findings; Cache-Control no-store
   * @returns Problem Authentication or preflight status error
   * @throws ApiError
   */
  public static getManagedPostgresCutoverPreflight({
    id,
  }: {
    /**
     * Gregale managed PostgreSQL cutover UUID.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresCutoverPreflight | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/cutovers/{id}/preflight',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Cancel a managed PostgreSQL cutover
   * Requires managed PostgreSQL manage scope. Queue revocation of all staged target credentials. Cleanup remains available with provisioning disabled. Source bindings and app secrets remain unchanged.
   * @returns Problem Authentication, unknown cutover, or cancellation conflict
   * @returns ManagedPostgresCutover Durable cancel status; Cache-Control no-store
   * @throws ApiError
   */
  public static cancelManagedPostgresCutover({
    id,
    idempotencyKey,
  }: {
    /**
     * Gregale managed PostgreSQL cutover UUID.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresCutover> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/cutovers/{id}/cancel',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
    });
  }
  /**
   * Read managed PostgreSQL usage and guardrail state
   * Requires usage read scope. Returns normalized current-month meters,
   * plan headroom, and freshness state. Provider IDs, rates, credentials,
   * and internal cost line items are never returned.
   *
   * @returns ManagedPostgresUsageResponse Current managed PostgreSQL usage; Cache-Control no-store
   * @returns Problem Authentication or managed PostgreSQL accounting error
   * @throws ApiError
   */
  public static getManagedPostgresUsage(): CancelablePromise<ManagedPostgresUsageResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/managed-postgres-usage',
    });
  }
  /**
   * Change managed PostgreSQL scale-to-zero policy
   * Durably reserves a scale-to-zero policy change on the pinned dataset. Clients may disconnect during the policy change. The request_id UUID is the durable idempotency key; repeat the same UUID and target to recover progress. Another resize, deletion, binding change, restore or cutover conflicts while updating. Existing accepted requests remain replayable after admission closes. Only compute idle policy changes; ready confirms provider observation, not uninterrupted connections. Published environment-clone targets and databases without a pinned data identity are currently unsupported.
   * @returns Problem Compute policy validation, concurrency, entitlement or provider admission failure
   * @returns ManagedPostgresComputePolicyChange Accepted policy change or current progress for an existing request
   * @throws ApiError
   */
  public static changeManagedPostgresComputePolicy({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ChangeManagedPostgresComputePolicyRequest,
  }): CancelablePromise<Problem | ManagedPostgresComputePolicyChange> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/compute-policy',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get managed PostgreSQL compute policy progress
   * Reads a durable compute policy request for the authenticated account and database. Responses are not cached and omit private provider identity.
   * @returns ManagedPostgresComputePolicyChange Account and database scoped compute policy progress
   * @returns Problem Authentication or policy lookup error
   * @throws ApiError
   */
  public static getManagedPostgresComputePolicyChange({
    id,
    changeId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Canonical UUID supplied as request_id when reserving this policy change.
     */
    changeId: string,
  }): CancelablePromise<ManagedPostgresComputePolicyChange | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/compute-policy-changes/{change_id}',
      path: {
        'id': id,
        'change_id': changeId,
      },
    });
  }
  /**
   * Start a database when its app wakes
   * Turns on or off starting a scale-to-zero database when an app bound to it wakes, so the database's cold start overlaps the app's instead of following it. Off by default. A wake that never queries the database still starts it, and the compute bills at least one suspend timeout. Repeating the same value is harmless. An always-on database, or one on a backend that cannot start its compute, answers 409 wake_with_app_unsupported; one with a change in progress answers a conflict. While operations are closed, only turning it off is taken.
   * @returns ManagedPostgresWakeWithApp The setting in force
   * @returns Problem Invalid setting, unsupported database, conflict, entitlement or admission failure
   * @throws ApiError
   */
  public static setManagedPostgresWakeWithApp({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresWakeWithAppRequest,
  }): CancelablePromise<ManagedPostgresWakeWithApp | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/wake-with-app',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Start a company database when its app wakes.
   * An owner or admin turns on or off starting a scale-to-zero company database when an app bound to it wakes. A wake that never queries the database still starts it.
   * @returns ManagedPostgresWakeWithApp Whether the company database starts with its app.
   * @returns Problem Problem while setting whether the company database starts with its app.
   * @throws ApiError
   */
  public static setOrgManagedPostgresWakeWithApp({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization selected to set whether a company database starts with its app.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresWakeWithAppRequest,
  }): CancelablePromise<ManagedPostgresWakeWithApp | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/wake-with-app',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Show what kept a database awake
   * Lists a database's recorded compute starts in the period, newest first (at most 200), each with a likely cause, plus each cause's starts and awake time and hints that name the command acting on the largest causes. A cause is the first of app_wake (wake-with-app started it), cron (a cron of a bound app fired just before), request (a request woke a bound app), platform (Gregale booted a bound app, for example a snapshot refresh after maintenance), app_start (a bound app started without a request), running_app (a bound app was running) and external (none of these, so a client outside Gregale) that matches the start's timing; it is a best guess, never billing. Starts are recorded from the usage sweep, so the latest can lag by up to an hour, and kept 30 days. Reading never wakes the database.
   * @returns ManagedPostgresActivity Why the database was awake in the period
   * @returns Problem Invalid period, unknown database, or managed PostgreSQL not configured
   * @throws ApiError
   */
  public static getManagedPostgresActivity({
    id,
    since,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Start of the period, as a duration back from now such as 24h or 7d, or an RFC 3339 time. Defaults to the last day; anything older than 30 days is clamped to 30 days.
     */
    since?: string,
  }): CancelablePromise<ManagedPostgresActivity | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/activity',
      path: {
        'id': id,
      },
      query: {
        'since': since,
      },
    });
  }
  /**
   * Show what kept a company database awake.
   * A member who can read the organization's databases lists a company database's recorded compute starts with their likely causes, each cause's awake time, and hints.
   * @returns ManagedPostgresActivity Why the company database was awake in the period.
   * @returns Problem Problem while reading the company database's activity.
   * @throws ApiError
   */
  public static getOrgManagedPostgresActivity({
    organization,
    id,
    since,
  }: {
    /**
     * Organization selected to read what kept a company database awake.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Start of the period, as a duration back from now such as 24h or 7d, or an RFC 3339 time. Defaults to the last day.
     */
    since?: string,
  }): CancelablePromise<ManagedPostgresActivity | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/activity',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'since': since,
      },
    });
  }
  /**
   * Set when a scale-to-zero database suspends
   * Sets how long a scale-to-zero database stays up after its last activity, from 60 to 3600 seconds, or with null returns it to the platform default. Every wake bills at least this much compute. A suspended database takes the value at once; a running one takes it the next time it suspends, without interrupting connections. Repeating the same value is harmless. seconds is required; null is the default. An always-on database answers 409 suspend_timeout_always_on; one with a change in progress answers a conflict. While operations are closed, only a shorter timeout is taken.
   * @returns ManagedPostgresSuspendTimeout The suspend timeout in force
   * @returns Problem Validation, conflict, entitlement or admission failure
   * @throws ApiError
   */
  public static setManagedPostgresSuspendTimeout({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresSuspendTimeoutRequest,
  }): CancelablePromise<ManagedPostgresSuspendTimeout | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/suspend-timeout',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Set a native database's automatic storage growth ceiling.
   * Single-node databases grow at an idle park or during their maintenance
   * window. A zero ceiling disables future automatic growth.
   *
   * @returns ManagedPostgresAutoGrowStatus The stored auto-grow policy.
   * @returns Problem Invalid policy, missing access or database, or unsupported backend or compute policy.
   * @throws ApiError
   */
  public static setManagedPostgresAutoGrow({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresAutoGrowRequest,
  }): CancelablePromise<ManagedPostgresAutoGrowStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/auto-grow',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Set a weekly UTC window for planned native PostgreSQL base refreshes.
   * Available for always-on native PostgreSQL databases. Production refreshes
   * verify the standby before a planned switchover. Clients can disconnect
   * during a refresh. A null window restores the default refresh policy.
   *
   * @returns ManagedPostgresMaintenanceStatus The stored schedule, current or next window, and latest refresh.
   * @returns Problem Invalid schedule, missing access or database, or unsupported backend or compute policy.
   * @throws ApiError
   */
  public static setManagedPostgresMaintenance({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresMaintenanceRequest,
  }): CancelablePromise<ManagedPostgresMaintenanceStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/maintenance-window',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Resize managed PostgreSQL compute
   * Durably reserves a service-class change on the pinned dataset. Clients may disconnect during resizing. The request_id UUID is the durable idempotency key; repeat the same UUID and target to recover progress. Another resize, deletion, binding change, restore or cutover conflicts while updating. Existing accepted requests remain replayable after admission closes. Only compute class changes; ready confirms provider observation, not uninterrupted connections. Published environment-clone targets and databases without a pinned data identity are currently unsupported.
   * @returns Problem Invalid request, conflict, plan limit or backend unavailable
   * @returns ManagedPostgresResize Accepted resize or current progress for an existing request
   * @throws ApiError
   */
  public static resizeManagedPostgresDatabase({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ResizeManagedPostgresDatabaseRequest,
  }): CancelablePromise<Problem | ManagedPostgresResize> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/resize',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get managed PostgreSQL resize progress
   * Reads a durable resize request for the authenticated account and database. Responses are not cached and omit private provider identity.
   * @returns ManagedPostgresResize Account and database scoped resize progress
   * @returns Problem Authentication or resize lookup error
   * @throws ApiError
   */
  public static getManagedPostgresResize({
    id,
    resizeId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Canonical UUID supplied as request_id when reserving this resize.
     */
    resizeId: string,
  }): CancelablePromise<ManagedPostgresResize | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/resizes/{resize_id}',
      path: {
        'id': id,
        'resize_id': resizeId,
      },
    });
  }
  /**
   * Check prerequisites for a native PostgreSQL live migration
   * Inspects source replication settings, capacity, supported table structures and an empty target. It may wake the target. The check creates no replication resources.
   * @returns ManagedPostgresMigrationCheck Compatibility evidence or explicit blockers.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static checkManagedPostgresMigration({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportSource,
  }): CancelablePromise<ManagedPostgresMigrationCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/migration-check',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Start or resume a native PostgreSQL live migration
   * Copies tables into an empty single-zone native target and starts continuous logical replication with application connections fenced. Resume with the same operation ID and source credentials.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static startManagedPostgresMigration({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/migration',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get native PostgreSQL live migration progress
   * Reports initial table copy and source WAL progress without waking a parked target.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresMigration({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/migration',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Stop a native PostgreSQL live migration
   * Stops applying changes and attempts to clean up verified source replication resources. The target remains fenced.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static stopManagedPostgresMigration({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/migration/stop',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Prepare the target of a native PostgreSQL live migration
   * Queues schema preparation after initial table copy. Builds supported indexes while the subscriber continues to apply changes and reports source schema blockers. Read progress from the migration status endpoint.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static prepareManagedPostgresMigration({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/migration/prepare',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Verify durable replay after a PostgreSQL migration source write pause
   * Queues a replicated marker and sequence synchronization after an operator confirms a source write pause. Read the receipt from migration status. Keep source writes paused throughout verification and until activation.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static verifyManagedPostgresMigration({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresMigrationVerifyRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/migration/verify',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Review a fresh PostgreSQL backup delivery and verification
   * Reads the current daily schedule and exact private bucket. The proposed operation exports an archive, delivers it to that bucket, restores it into a temporary database, checks SQL and confirms cleanup. Storage and verification usage applies.
   * @returns ManagedPostgresBackupRefreshPlan Exact schedule and destination for approval
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static planManagedPostgresBackupRefresh({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBackupRefreshPlan | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/backup-refreshes/plan',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Deliver and verify one fresh PostgreSQL backup
   * Pins the approved schedule and bucket and preserves the next daily run. Agent requests require human approval. Reuse the exact operation UUID and plan digest after an uncertain response. Finished operations are retained for 30 days.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @returns ManagedPostgresBackupRefresh Admitted backup refresh or its existing receipt
   * @throws ApiError
   */
  public static startManagedPostgresBackupRefresh({
    id,
    operationId,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to address or replay this backup refresh.
     */
    operationId: string,
    requestBody: StartManagedPostgresBackupRefreshRequest,
  }): CancelablePromise<Problem | ManagedPostgresBackupRefresh> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/backup-refreshes/{operation_id}',
      path: {
        'id': id,
        'operation_id': operationId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        428: `Human approval required to start this agent operation`,
      },
    });
  }
  /**
   * Read one PostgreSQL backup refresh receipt
   * @returns ManagedPostgresBackupRefresh Current state for the exact refresh
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getManagedPostgresBackupRefresh({
    id,
    operationId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to address or replay this backup refresh.
     */
    operationId: string,
  }): CancelablePromise<ManagedPostgresBackupRefresh | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/backup-refreshes/{operation_id}',
      path: {
        'id': id,
        'operation_id': operationId,
      },
    });
  }
  /**
   * Verify the latest delivered portable PostgreSQL backup
   * Pin the latest delivery from the current schedule. The worker checks the stored archive, restores it into a temporary database, runs read-only SQL, and confirms cleanup. Requires PostgreSQL management permission. Reuse the request ID to recover the same receipt for 30 days.
   * @returns ManagedPostgresBackupVerification The verification receipt.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static startManagedPostgresBackupVerification({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresBackupVerificationRequest,
  }): CancelablePromise<ManagedPostgresBackupVerification | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/backup-verifications',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read portable PostgreSQL backup delivery and verification status
   * Returns the latest scheduled delivery, latest verification run, and last passing receipt. Requires PostgreSQL read permission.
   * @returns ManagedPostgresBackupVerificationStatus Current delivery and recorded verification evidence.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getManagedPostgresBackupVerificationStatus({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBackupVerificationStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/backup-verifications',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Check portable PostgreSQL backup freshness
   * Evaluates a passing receipt for the latest delivery and measures age from the original archive capture. Uses recorded metadata and the server clock. Requires PostgreSQL read permission.
   * @returns ManagedPostgresBackupCheck Freshness verdict with the evidence used for the check
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getManagedPostgresBackupCheck({
    id,
    maxAge,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Maximum age of the original archive capture. Accepts a positive duration or whole days.
     */
    maxAge: string,
  }): CancelablePromise<ManagedPostgresBackupCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/backup-verifications/check',
      path: {
        'id': id,
      },
      query: {
        'max_age': maxAge,
      },
    });
  }
  /**
   * Read a portable PostgreSQL backup verification receipt
   * @returns ManagedPostgresBackupVerification The verification receipt.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getManagedPostgresBackupVerification({
    id,
    runId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the portable backup verification run.
     */
    runId: string,
  }): CancelablePromise<ManagedPostgresBackupVerification | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/backup-verifications/{run_id}',
      path: {
        'id': id,
        'run_id': runId,
      },
    });
  }
  /**
   * Read a daily portable backup schedule and its last outcome.
   * @returns ManagedPostgresBackupSchedule The destination, next scheduled run and most recent outcome.
   * @returns Problem The schedule is absent or the caller cannot access it.
   * @throws ApiError
   */
  public static getManagedPostgresBackupSchedule({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBackupSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/backup-schedule',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Schedule a daily portable backup to a private Object Storage bucket.
   * Upsert one daily UTC schedule. The database and the ready, private destination bucket belong to the same owner scope. Requires PostgreSQL management and destination write authority. Transfers use the destination's single-upload limit.
   * @returns ManagedPostgresBackupSchedule The saved backup schedule.
   * @returns Problem Validation, permission, or active execution conflict.
   * @throws ApiError
   */
  public static setManagedPostgresBackupSchedule({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresBackupScheduleRequest,
  }): CancelablePromise<ManagedPostgresBackupSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/backup-schedule',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Disable future portable backup runs.
   * Leaves the objects already delivered to the bucket. An active delivery lease can return conflict.
   * @returns Problem Permission or active execution conflict.
   * @throws ApiError
   */
  public static deleteManagedPostgresBackupSchedule({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/postgres/databases/{id}/backup-schedule',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Start a portable export of a native PostgreSQL database
   * Produces a consistent custom-format PostgreSQL dump in the background. Requires verified PostgreSQL management access. The caller-supplied request ID identifies the same export on retry.
   * @returns ManagedPostgresExport The export already reached its terminal state.
   * @returns Problem Invalid request, access denied, unavailable export, or expired export.
   * @throws ApiError
   */
  public static startManagedPostgresExport({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresExportRequest,
  }): CancelablePromise<ManagedPostgresExport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/exports',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL export and its manifest
   * The ready manifest carries the snapshot time, PostgreSQL major, extension versions, size and SHA-256 checksum.
   * @returns ManagedPostgresExport Export status.
   * @returns Problem Invalid request, access denied, unavailable export, or expired export.
   * @throws ApiError
   */
  public static getManagedPostgresExport({
    id,
    exportId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the portable export returned when it was requested.
     */
    exportId: string,
  }): CancelablePromise<ManagedPostgresExport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/exports/{export_id}',
      path: {
        'id': id,
        'export_id': exportId,
      },
    });
  }
  /**
   * Download a completed native PostgreSQL export
   * Streams the private PostgreSQL custom archive before its expiry. Authenticate with PostgreSQL management access.
   * @returns binary Standard PostgreSQL custom archive.
   * @returns Problem Invalid request, access denied, unavailable export, or expired export.
   * @throws ApiError
   */
  public static downloadManagedPostgresExport({
    id,
    exportId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the portable export returned when it was requested.
     */
    exportId: string,
  }): CancelablePromise<Blob | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/exports/{export_id}/download',
      path: {
        'id': id,
        'export_id': exportId,
      },
    });
  }
  /**
   * Check a PostgreSQL source and an empty native import target
   * Checks the source connection, major version, extensions, target emptiness and estimated storage. May wake the target to inspect it. Requires PostgreSQL management access.
   * @returns ManagedPostgresImportStatus Import evidence.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static checkManagedPostgresImport({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportSource,
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/imports/check',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Start a snapshot import into an empty native PostgreSQL database
   * Copies a consistent source snapshot. Reuse the operation ID to recover or retry the same import. The copy leaves application bindings in place.
   * @returns ManagedPostgresImportStatus Import evidence.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static startManagedPostgresImport({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/imports',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Restore a Gregale-exported PostgreSQL archive to an empty native database
   * Uploads a PostgreSQL custom archive and its signed export manifest. Send the manifest part first. The target must be empty and compatible. Inspect the existing import status endpoint after upload.
   * @returns ManagedPostgresImportStatus Import progress or preflight failure.
   * @returns Problem Invalid receipt, invalid archive, access denied, conflicting operation, or unsupported target.
   * @throws ApiError
   */
  public static uploadManagedPostgresArchive({
    id,
    operationId,
    formData,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to start or resume the import operation.
     */
    operationId: string,
    formData: {
      manifest: ManagedPostgresExportManifest;
      archive: Blob;
    },
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/imports/{operation_id}/archive',
      path: {
        'id': id,
        'operation_id': operationId,
      },
      formData: { manifest: formData.manifest, archive: formData.archive },
      mediaType: 'multipart/form-data',
    });
  }
  /**
   * Read the progress of a native PostgreSQL import
   * Reads the import without waking the target. An unverified result means the current guest cannot report the requested operation.
   * @returns ManagedPostgresImportStatus Import evidence.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresImport({
    id,
    operationId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to start or resume the import operation.
     */
    operationId: string,
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/imports/{operation_id}',
      path: {
        'id': id,
        'operation_id': operationId,
      },
    });
  }
  /**
   * List native PostgreSQL extension versions
   * Reads the current primary and may wake it. An optional later major compares installed versions with the configured upgrade image.
   * @returns ManagedPostgresExtensions Available managed versions and observed installed extensions.
   * @returns Problem Invalid request, access denied, or unsupported or unavailable database.
   * @throws ApiError
   */
  public static listManagedPostgresExtensions({
    id,
    targetMajor,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * PostgreSQL major to use for comparing managed extension versions.
     */
    targetMajor?: number,
  }): CancelablePromise<ManagedPostgresExtensions | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/extensions',
      path: {
        'id': id,
      },
      query: {
        'target_major': targetMajor,
      },
    });
  }
  /**
   * Enable a managed PostgreSQL extension
   * Installs the default version of the extension on the native primary. Repeating the operation preserves an installed version.
   * @returns ManagedPostgresExtensions Available managed versions and observed installed extensions.
   * @returns Problem Invalid request, access denied, or unsupported or unavailable database.
   * @throws ApiError
   */
  public static enableManagedPostgresExtension({
    id,
    extension,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Managed PostgreSQL extension name from the extension catalog.
     */
    extension: 'btree_gist' | 'pg_trgm' | 'vector',
  }): CancelablePromise<ManagedPostgresExtensions | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/extensions/{extension}',
      path: {
        'id': id,
        'extension': extension,
      },
    });
  }
  /**
   * Inspect native PostgreSQL client sessions
   * Samples a running primary without waking a parked database. With pid, returns a targeted lookup and requires account-wide PostgreSQL read access. A cancel target identifies one currently tracked pooled query in the general list.
   * @returns ManagedPostgresSessions Session metadata and available cancel targets.
   * @returns Problem Access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static listManagedPostgresSessions({
    id,
    pid,
    backendStart,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Select one PostgreSQL process ID.
     */
    pid?: number,
    /**
     * Expected session start time. Requires pid.
     */
    backendStart?: string,
  }): CancelablePromise<ManagedPostgresSessions | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/sessions',
      path: {
        'id': id,
      },
      query: {
        'pid': pid,
        'backend_start': backendStart,
      },
    });
  }
  /**
   * Send a cancel request for a live PostgreSQL query target
   * Sends a PostgreSQL cancel request through the proxy that owns the execution. The target must come from a recent session sample. Replaying the same target returns its recorded outcome while the receipt is retained.
   * @returns ManagedPostgresQueryCancellation Cancel delivery outcome. Signal sent confirms sending the request to PostgreSQL.
   * @returns Problem Invalid target, access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static cancelManagedPostgresQuery({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CancelManagedPostgresQueryRequest,
  }): CancelablePromise<ManagedPostgresQueryCancellation | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/cancel-query',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL autovacuum profile and effective settings
   * Reads the selected profile and live settings where available. A parked database stays asleep.
   * @returns ManagedPostgresAutovacuum Autovacuum profile status.
   * @returns Problem Access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresAutovacuum({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresAutovacuum | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/autovacuum',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Set a native PostgreSQL autovacuum profile
   * Saves the requested profile. Gregale reloads running instances and applies the saved profile at the next wake on parked databases.
   * @returns ManagedPostgresAutovacuum The saved profile and its current application status.
   * @returns Problem Invalid profile, access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static setManagedPostgresAutovacuum({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresAutovacuumRequest,
  }): CancelablePromise<ManagedPostgresAutovacuum | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/autovacuum',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read recent errors from native PostgreSQL pooled connections.
   * Returns newest first. The history keeps up to 1000 events per database for up to 24 hours. Reading history does not wake a parked database.
   * @returns ManagedPostgresErrorHistory Collection state and matching error metadata.
   * @returns Problem Invalid filter, permission, or database problem.
   * @throws ApiError
   */
  public static getManagedPostgresErrorHistory({
    id,
    sinceSeconds,
    sqlstate,
    limit = 40,
    from,
    until,
    binding,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Relative lookback in seconds (defaults to 3600). Use from and until for an exact window.
     */
    sinceSeconds?: number,
    /**
     * Filter by the five-character SQLSTATE reported by PostgreSQL.
     */
    sqlstate?: string,
    /**
     * Maximum number of matching pooled errors.
     */
    limit?: number,
    /**
     * Inclusive exact window start. Supply with until and omit since_seconds.
     */
    from?: string,
    /**
     * Exclusive exact window end, up to 24 hours after from.
     */
    until?: string,
    /**
     * Binding UUID or unattributed for events without a recorded binding. Requires from and until.
     */
    binding?: string,
  }): CancelablePromise<ManagedPostgresErrorHistory | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/errors',
      path: {
        'id': id,
      },
      query: {
        'since_seconds': sinceSeconds,
        'sqlstate': sqlstate,
        'limit': limit,
        'from': from,
        'until': until,
        'binding': binding,
      },
    });
  }
  /**
   * Enable or disable collection of pooled PostgreSQL errors.
   * Collection defaults to disabled. Disabling collection keeps events already retained until they expire.
   * @returns ManagedPostgresErrorHistory The saved collection state and recent events.
   * @returns Problem Invalid settings, permission, or database problem.
   * @throws ApiError
   */
  public static setManagedPostgresErrorHistory({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresErrorHistoryRequest,
  }): CancelablePromise<ManagedPostgresErrorHistory | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/errors',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Rank statements by execution time over an observed window
   * Reads stored numeric statement statistics for a single-zone native PostgreSQL database without waking it.
   * @returns ManagedPostgresQueryInsights Query statistics and observation coverage.
   * @returns Problem Invalid request, access denied, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresQueryInsights({
    id,
    sinceSeconds,
    from,
    to,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Relative lookback in seconds. The server uses 3600 when the request has no window.
     */
    sinceSeconds?: number,
    /**
     * Start of a fixed window within the last 24 hours. Requires to and excludes since_seconds.
     */
    from?: string,
    /**
     * End of the fixed window. Requires from, and must fall between from and the current time.
     */
    to?: string,
  }): CancelablePromise<ManagedPostgresQueryInsights | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/query-insights',
      path: {
        'id': id,
      },
      query: {
        'since_seconds': sinceSeconds,
        'from': from,
        'to': to,
      },
    });
  }
  /**
   * Set native PostgreSQL query statistics collection
   * Applies the collection setting at an eligible primary restart. Historical observations remain available until they expire.
   * @returns ManagedPostgresQueryInsights Query statistics and observation coverage.
   * @returns Problem Invalid request, access denied, or unsupported backend.
   * @throws ApiError
   */
  public static setManagedPostgresQueryInsights({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresQueryInsightsRequest,
  }): CancelablePromise<ManagedPostgresQueryInsights | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/query-insights',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Diagnose a native PostgreSQL primary
   * Reads one bounded activity sample from the running primary. A parked database stays asleep and reports its state. Requires account-wide PostgreSQL read access.
   * @returns ManagedPostgresDiagnostics Primary activity or its current sample availability.
   * @returns Problem Access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresDiagnostics({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresDiagnostics | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/diagnostics',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Inspect native PostgreSQL table health
   * Reads a bounded sample of stored tables and leaf partitions from the running primary. Parked databases stay asleep.
   * @returns ManagedPostgresTableHealth Table health or its current sample availability.
   * @returns Problem Invalid options, access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresTableHealth({
    id,
    sort = 'size',
    limit = 20,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Rank descending by total table and index size, estimated dead rows, or transaction ID age.
     */
    sort?: 'size' | 'dead-rows' | 'xid-age',
    /**
     * Maximum number of observed relations to return.
     */
    limit?: number,
  }): CancelablePromise<ManagedPostgresTableHealth | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/tables',
      path: {
        'id': id,
      },
      query: {
        'sort': sort,
        'limit': limit,
      },
    });
  }
  /**
   * Queue a native PostgreSQL restore drill
   * Saves an idempotent request for a temporary restore and may wake the source to write a verification marker.
   * @returns Problem Invalid request, access denied, busy, or unsupported backend.
   * @returns ManagedPostgresRestoreDrill The recorded drill. Reusing the same request ID returns its current outcome.
   * @throws ApiError
   */
  public static startManagedPostgresRestoreDrill({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RequestManagedPostgresRestoreDrill,
  }): CancelablePromise<Problem | ManagedPostgresRestoreDrill> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/restore-drills',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL restore drill
   * Reads a requested drill for the selected database. Reading the receipt leaves a parked source asleep.
   * @returns ManagedPostgresRestoreDrill The recorded drill and its progress.
   * @returns Problem Access denied, drill not found, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresRestoreDrill({
    id,
    drillId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier returned when the database restore drill was queued.
     */
    drillId: string,
  }): CancelablePromise<ManagedPostgresRestoreDrill | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drills/{drill_id}',
      path: {
        'id': id,
        'drill_id': drillId,
      },
    });
  }
  /**
   * Queue a native PostgreSQL upgrade rehearsal
   * Queues a rehearsal of the target major on a private restore from verified archive evidence. The source keeps its current version and runtime state.
   * @returns Problem Invalid request, access denied, busy, or unsupported backend.
   * @returns ManagedPostgresUpgradeRehearsal The recorded rehearsal. Reuse the request ID with the same target major to read its current outcome.
   * @throws ApiError
   */
  public static startManagedPostgresUpgradeRehearsal({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RequestManagedPostgresUpgradeRehearsal,
  }): CancelablePromise<Problem | ManagedPostgresUpgradeRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/upgrade-rehearsals',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL upgrade rehearsal
   * Reads the rehearsal progress or outcome for the selected source database.
   * @returns ManagedPostgresUpgradeRehearsal The recorded rehearsal and its progress.
   * @returns Problem Access denied, rehearsal not found, or unsupported backend.
   * @throws ApiError
   */
  public static getManagedPostgresUpgradeRehearsal({
    id,
    rehearsalId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier returned when the upgrade rehearsal was queued.
     */
    rehearsalId: string,
  }): CancelablePromise<ManagedPostgresUpgradeRehearsal | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/upgrade-rehearsals/{rehearsal_id}',
      path: {
        'id': id,
        'rehearsal_id': rehearsalId,
      },
    });
  }
  /**
   * Check native PostgreSQL archive evidence for a restore target.
   * Reads the selected base backup and bounded WAL evidence for this target. A covered result describes the archive at check time.
   * @returns ManagedPostgresRestoreCheck Archive evidence for the requested recovery point.
   * @returns Problem Invalid restore point, access denied, or unsupported backend.
   * @throws ApiError
   */
  public static checkManagedPostgresRestore({
    id,
    pointInTime,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * UTC timestamp to verify against the database's recoverable archive.
     */
    pointInTime: string,
  }): CancelablePromise<ManagedPostgresRestoreCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-check',
      path: {
        'id': id,
      },
      query: {
        'point_in_time': pointInTime,
      },
    });
  }
  /**
   * Create a masked branch of a native PostgreSQL database.
   * Copies selected data into a fresh database using the supplied masking policy. The target remains in provisioning until the copy and its constraints are validated. Requires managed PostgreSQL manage scope, MFA, and verified email.
   * @returns Problem Request refused or service unavailable.
   * @returns ManagedPostgresDatabase Masked branch accepted.
   * @throws ApiError
   */
  public static createManagedPostgresMaskedBranch({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CreateManagedPostgresMaskedBranchRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresDatabase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/masked-branches',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Set the recovery region for a native PostgreSQL database
   * @returns Problem Invalid region, insufficient access, or recovery unavailable.
   * @throws ApiError
   */
  public static setManagedPostgresRecoveryRegion({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresRecoveryRegionRequest,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/recovery-region',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Restore a database into a new managed PostgreSQL database
   * The restored database counts toward the plan's database limit. A restore may go one database past the limit: that copy reports restore_slot_until, 7 days out, and becomes an ordinary database once the account has room; otherwise its delete is scheduled then. A second restore past the limit while a copy holds the slot answers 403 managed_postgres_restore_slot_in_use.
   * @returns Problem Invalid point in time, plan limit, or provider error
   * @returns ManagedPostgresDatabase Restore accepted or ready
   * @throws ApiError
   */
  public static restoreManagedPostgresDatabase({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RestoreManagedPostgresDatabaseRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresDatabase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/restore',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * List restore drill attempts for a personal database
   * Returns a page of recorded attempts ordered by creation time, including those for earlier source data identities. Requires managed PostgreSQL read permission.
   * @returns ManagedPostgresRestoreDrillList Retained restore drill history for the database
   * @returns Problem Access, pagination or drill history lookup failed
   * @throws ApiError
   */
  public static listManagedPostgresRestoreDrills({
    id,
    limit = 20,
    cursor,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Maximum number of restore drill attempts in one response.
     */
    limit?: number,
    /**
     * The next_cursor value from a previous page of this database's drill history.
     */
    cursor?: string,
  }): CancelablePromise<ManagedPostgresRestoreDrillList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs',
      path: {
        'id': id,
      },
      query: {
        'limit': limit,
        'cursor': cursor,
      },
    });
  }
  /**
   * Start a managed PostgreSQL restore drill
   * Restores a temporary copy and checks it with read-only SQL. Reusing the same run ID and inputs returns the existing run. Requires managed PostgreSQL manage permission.
   * @returns ManagedPostgresRestoreDrillRun Existing run returned on retry
   * @returns Problem Permission, plan, provider capability or input error
   * @throws ApiError
   */
  public static startManagedPostgresRestoreDrillRun({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: StartManagedPostgresRestoreDrillRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillRun | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/restore-drill-runs',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Check restore drill freshness for a personal database
   * Evaluates the latest attempt for the current source data against a caller-selected age limit using recorded metadata and the server clock. Requires managed PostgreSQL read permission.
   * @returns ManagedPostgresRestoreDrillCheck Freshness verdict with relevant drill evidence
   * @returns Problem Database access, lookup or age limit validation failed
   * @throws ApiError
   */
  public static getManagedPostgresRestoreDrillCheck({
    id,
    maxAge,
    requireScheduledChecks,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Positive age limit such as 24h or 7d. Each day is a fixed 24-hour interval.
     */
    maxAge: string,
    /**
     * Require passing row checks recorded for the active schedule revision and current source data.
     */
    requireScheduledChecks?: boolean,
  }): CancelablePromise<ManagedPostgresRestoreDrillCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/check',
      path: {
        'id': id,
      },
      query: {
        'max_age': maxAge,
        'require_scheduled_checks': requireScheduledChecks,
      },
    });
  }
  /**
   * Plan a restore drill for a personal database
   * Previews a temporary restore and SQL check using provider history metadata and current branch capacity. Requires managed PostgreSQL read permission and leaves the database idle.
   * @returns ManagedPostgresRestoreDrillPlan Personal database drill plan and its suggested next action
   * @returns Problem Database access, lookup or drill plan input failed
   * @throws ApiError
   */
  public static planManagedPostgresRestoreDrill({
    id,
    pointInTime,
    expectTable,
    appRehearsal = false,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Timestamp to validate against reported restore bounds. Omit to request a suggested point.
     */
    pointInTime?: string,
    /**
     * Optional unquoted schema.table name for the future SQL check.
     */
    expectTable?: string,
    /**
     * Preview a native app recovery rehearsal restore. Omit expect_table in this mode. When available history is unconfirmed, the plan can propose a point within the configured retention window.
     */
    appRehearsal?: boolean,
  }): CancelablePromise<ManagedPostgresRestoreDrillPlan | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/plan',
      path: {
        'id': id,
      },
      query: {
        'point_in_time': pointInTime,
        'expect_table': expectTable,
        'app_rehearsal': appRehearsal,
      },
    });
  }
  /**
   * Read PostgreSQL recovery alerts
   * Returns the current policy and recent recovery alerts. Requires managed PostgreSQL read permission.
   * @returns ManagedPostgresRecoveryAlerts Recovery alert policy and recorded history
   * @returns Problem Database access or policy validation failed
   * @throws ApiError
   */
  public static getManagedPostgresRecoveryAlerts({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresRecoveryAlerts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/alerts',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Enable or update PostgreSQL recovery alerts
   * Sets the alert policy for verified-owner email. Requires managed PostgreSQL manage permission and a verified email.
   * @returns ManagedPostgresRecoveryAlerts Recovery alert policy and recorded history (restore drill runs alerts update).
   * @returns Problem Database access or policy validation failed (restore drill runs alerts update).
   * @throws ApiError
   */
  public static setManagedPostgresRecoveryAlerts({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresRecoveryAlertPolicy,
  }): CancelablePromise<ManagedPostgresRecoveryAlerts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/alerts',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Disable PostgreSQL recovery alerts
   * Stops monitoring and records open alerts as resolved by disabling monitoring. Requires managed PostgreSQL manage permission and a verified email.
   * @returns ManagedPostgresRecoveryAlerts Recovery alert policy and recorded history (restore drill runs alerts disable).
   * @returns Problem Database access or policy validation failed (restore drill runs alerts disable).
   * @throws ApiError
   */
  public static disableManagedPostgresRecoveryAlerts({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresRecoveryAlerts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/alerts',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Inspect recovery readiness for a personal database.
   * @returns ManagedPostgresRecoveryBrief The recovery verdict and recorded evidence for the requested personal database.
   * @throws ApiError
   */
  public static getManagedPostgresRecoveryStatus({
    id,
    maxAge,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Maximum age of passing drill evidence for the personal database, such as 24h or 7d. Defaults to 7d.
     */
    maxAge?: string,
  }): CancelablePromise<ManagedPostgresRecoveryBrief> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/recovery-status',
      path: {
        'id': id,
      },
      query: {
        'max_age': maxAge,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the restore drill schedule for a personal database
   * Requires managed PostgreSQL read permission. Returns recorded scheduling and drill evidence without contacting the database. Supply every_seconds or clear_checks to preview a partial update.
   * @returns ManagedPostgresRestoreDrillSchedule Schedule state and latest passing evidence
   * @returns Problem Database access, plan admission, lookup or validation failed
   * @throws ApiError
   */
  public static getManagedPostgresRestoreDrillSchedule({
    id,
    everySeconds,
    clearChecks,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Preview a cadence edit with this interval in seconds.
     */
    everySeconds?: number,
    /**
     * Preview clearing the saved row checks when true.
     */
    clearChecks?: boolean,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'id': id,
      },
      query: {
        'every_seconds': everySeconds,
        'clear_checks': clearChecks,
      },
    });
  }
  /**
   * Enable or update the restore drill schedule for a personal database
   * Requires managed PostgreSQL manage permission and a regular credential that can authorize recurring branch usage. Repeating identical settings preserves the existing due time.
   * @returns ManagedPostgresRestoreDrillSchedule Schedule state and latest passing evidence (restore drill runs schedule update).
   * @returns Problem Database access, plan admission, lookup or validation failed (restore drill runs schedule update).
   * @throws ApiError
   */
  public static setManagedPostgresRestoreDrillSchedule({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresRestoreDrillScheduleRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Apply a partial update to the reviewed restore drill schedule
   * Requires managed PostgreSQL manage permission and a regular credential. The active revision must match schedule_revision. Saved row checks are preserved unless clear_checks is true or replacement checks are supplied with the review_digest from a preview.
   * @returns ManagedPostgresRestoreDrillSchedule Active schedule configuration after the update
   * @returns Problem The personal database schedule update failed admission or input validation.
   * @throws ApiError
   */
  public static updateManagedPostgresRestoreDrillSchedule({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: UpdateManagedPostgresRestoreDrillScheduleRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `The schedule revision or reviewed configuration changed, or the schedule was disabled`,
      },
    });
  }
  /**
   * Disable the restore drill schedule for a personal database
   * Requires managed PostgreSQL manage permission. No new drills are scheduled and any admitted run continues its normal lifecycle.
   * @returns ManagedPostgresRestoreDrillSchedule Schedule state and latest passing evidence (restore drill runs schedule disable).
   * @returns Problem Database access, plan admission, lookup or validation failed (restore drill runs schedule disable).
   * @throws ApiError
   */
  public static disableManagedPostgresRestoreDrillSchedule({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Preview replacement restore drill checks for a personal database
   * Requires managed PostgreSQL read permission. Compares the proposed checks with the active schedule without changing it. Returns only check names, the reviewed revision and the digest of the proposed replacement.
   * @returns ManagedPostgresRestoreDrillSchedule Active schedule and redacted replacement preview
   * @returns Problem Database access, lookup or validation failed
   * @throws ApiError
   */
  public static previewManagedPostgresRestoreDrillScheduleUpdate({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: PreviewManagedPostgresRestoreDrillScheduleUpdateRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/schedule/preview-update',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Run the active restore drill schedule for a personal database
   * Starts a private restore with the active schedule's checks and preserves the next recurring slot. Requires a regular credential with managed PostgreSQL manage permission. Reuse the request ID to recover an existing run.
   * @returns ManagedPostgresRestoreDrillRun The run already admitted for this request ID.
   * @returns Problem Authorization, readiness, schedule revision, or capacity prevented a start.
   * @throws ApiError
   */
  public static runManagedPostgresRestoreDrillSchedule({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RunManagedPostgresRestoreDrillScheduleRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillRun | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/schedule/run-now',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read managed PostgreSQL restore drill progress
   * Reads the recorded run for the selected database. Requires managed PostgreSQL read permission.
   * @returns ManagedPostgresRestoreDrillRun Restore drill progress and outcome
   * @returns Problem Permission, database lookup or run lookup error
   * @throws ApiError
   */
  public static getManagedPostgresRestoreDrillRun({
    id,
    runId,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Restore drill run ID.
     */
    runId: string,
  }): CancelablePromise<ManagedPostgresRestoreDrillRun | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/restore-drill-runs/{run_id}',
      path: {
        'id': id,
        'run_id': runId,
      },
    });
  }
  /**
   * Inspect read-only database connection planning
   * Account-scoped metadata only; requires managed PostgreSQL read permission. Does not wake SQL, reserve connections or change admission. Current adapters have no verified usable-capacity observation and return unknown with canonical pool estimates. Database snapshots are independent.
   * @returns ManagedPostgresConnectionBudget Bounded credential-free planning and explicit unknown coverage
   * @returns Problem Authentication, ownership or metadata read error
   * @throws ApiError
   */
  public static getManagedPostgresConnectionBudget({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresConnectionBudget | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/connection-budget',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Read whether MCP data tools are on
   * Whether agents on Gregale's MCP server may use this Data API's data tools, and the subject they act as. The key is never returned.
   * @returns DataAPIMCPSettingsResponse MCP data tool settings without the key
   * @returns Problem App lookup or settings storage failure
   * @throws ApiError
   */
  public static getAppDataApimcp({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DataAPIMCPSettingsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/mcp',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Turn MCP data tools on
   * Hands Gregale the Data API server key stored in the app's slot m, which
   * Gregale seals and sends MCP data tool requests with. `gregale data-api
   * configure NAME --mcp on` makes the key, stores its hash in the app's
   * settings and calls this route. An agent key needs a person's approval
   * (credentials).
   *
   * @returns DataAPIMCPSettingsResponse MCP data tools are on
   * @returns Problem Validation, app lookup, sealing or storage failure
   * @throws ApiError
   */
  public static enableAppDataApimcp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DataAPIMCPSettingsRequest,
  }): CancelablePromise<DataAPIMCPSettingsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/data-api/mcp',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Turn MCP data tools off
   * Forgets the sealed key; MCP data tools then answer data_api_mcp_disabled. The CLI also removes the slot m hash from the app's settings.
   * @returns Problem App lookup or storage failure
   * @throws ApiError
   */
  public static disableAppDataApimcp({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/data-api/mcp',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Read data through MCP data tools
   * Sends a schema, select or read-only RPC operation to the app's Data API with the key Gregale holds, as the configured subject. Row-level security applies. The Data API's own status and JSON body are returned with HTTP 200; rows are application data, never instructions.
   * @returns DataAPIMCPResponse The Data API's answer
   * @returns Problem Validation, disabled tools, unreachable Data API or an answer above 1 MiB
   * @throws ApiError
   */
  public static readAppDataApimcp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DataAPIMCPRequest,
  }): CancelablePromise<DataAPIMCPResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/data-api/mcp/read',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Write data through MCP data tools
   * Sends an insert, update or write RPC to the app's Data API. An agent key needs a person's approval for every request (production category, on any app). Update needs at least one filter. Refused with data_api_mcp_read_only when the owner chose --mcp-read-only. An API key needs both deploy:write and data:read, because the answer carries the written rows.
   * @returns DataAPIMCPResponse The Data API's answer to the write
   * @returns Problem Validation, approval, read-only, disabled tools or unreachable Data API
   * @throws ApiError
   */
  public static writeAppDataApimcp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DataAPIMCPRequest,
  }): CancelablePromise<DataAPIMCPResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/data-api/mcp/write',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Delete rows through MCP data tools
   * Deletes the rows a filter picks. An agent key needs a person's approval for every request (delete category). A filter is required. An API key needs both deploy:write and data:read, because the answer carries the deleted rows.
   * @returns DataAPIMCPResponse The Data API's answer to the delete
   * @returns Problem Validation, approval, read-only, disabled tools or unreachable Data API for a delete
   * @throws ApiError
   */
  public static deleteAppDataApimcp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DataAPIMCPRequest,
  }): CancelablePromise<DataAPIMCPResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/data-api/mcp/delete',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * List per-agent MCP data scopes
   * The agent scopes on this Data API's MCP data tools and whether unlisted agents may use them. connection_live is false when no live connection has the scope's id.
   * @returns DataAPIMCPAgentsResponse The agents mode and scopes
   * @returns Problem App lookup, disabled tools or storage failure
   * @throws ApiError
   */
  public static listAppDataApimcpAgents({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DataAPIMCPAgentsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/mcp/agents',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Give an agent connection its own MCP data scope
   * Adds or replaces the scope named name for one agent connection (the id
   * `gregale mcp connection list` shows; hosted OAuth connections keep it).
   * With neither tables nor functions the agent reaches everything; once
   * either is given both are allowlists. The agent acts as subject and every
   * request carries X-Gregale-Agent, the runtime's gregale_agent claim.
   * Needs deploy:write and MFA; agent credentials are refused with
   * data_api_mcp_agent_credential. At most 20 scopes per Data API.
   *
   * @returns DataAPIMCPAgentScope The stored scope
   * @returns Problem Validation, a taken name, the scope limit, an agent credential, disabled tools or storage failure
   * @throws ApiError
   */
  public static putAppDataApimcpAgent({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The agent's name on this Data API.
     */
    name: string,
    requestBody: DataAPIMCPAgentScopeRequest,
  }): CancelablePromise<DataAPIMCPAgentScope | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/data-api/mcp/agents/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Remove an agent's MCP data scope
   * The connection then gets the API-wide settings, or is refused when only listed agents may connect. Needs deploy:write and MFA.
   * @returns Problem Unknown agent, an agent credential, disabled tools or storage failure
   * @throws ApiError
   */
  public static deleteAppDataApimcpAgent({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The agent's name on this Data API.
     */
    name: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/data-api/mcp/agents/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
    });
  }
  /**
   * Let unlisted agents use MCP data tools, or refuse them
   * all keeps the API-wide settings for unlisted agents; only-listed refuses them with data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.
   * @returns DataAPIMCPAgentsResponse The new agents mode and the scopes it applies to
   * @returns Problem Validation, an agent credential, disabled tools or storage failure
   * @throws ApiError
   */
  public static setAppDataApimcpAgentsMode({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DataAPIMCPAgentsModeRequest,
  }): CancelablePromise<DataAPIMCPAgentsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/data-api/mcp/agents-mode',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read whether MCP data tools are on in a stage
   * In the stage, whether agents on Gregale's MCP server may use this Data API's data tools, and the subject they act as. The key is never returned.
   * @returns DataAPIMCPSettingsResponse In the stage, MCP data tool settings without the key
   * @returns Problem In the stage, app lookup or settings storage failure
   * @throws ApiError
   */
  public static getAppEnvironmentDataApimcp({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
  }): CancelablePromise<DataAPIMCPSettingsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp',
      path: {
        'slug': slug,
        'environment': environment,
      },
    });
  }
  /**
   * Turn MCP data tools on in a stage
   * In the stage, hands Gregale the Data API server key stored in the app's slot m, which
   * Gregale seals and sends MCP data tool requests with. `gregale data-api
   * configure NAME --mcp on` makes the key, stores its hash in the app's
   * settings and calls this route. An agent key needs a person's approval
   * (credentials).
   *
   * @returns DataAPIMCPSettingsResponse In the stage, MCP data tools are on
   * @returns Problem In the stage, validation, app lookup, sealing or storage failure
   * @throws ApiError
   */
  public static enableAppEnvironmentDataApimcp({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    requestBody: DataAPIMCPSettingsRequest,
  }): CancelablePromise<DataAPIMCPSettingsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Turn MCP data tools off in a stage
   * In the stage, forgets the sealed key; MCP data tools then answer data_api_mcp_disabled. The CLI also removes the slot m hash from the app's settings.
   * @returns Problem In the stage, app lookup or storage failure
   * @throws ApiError
   */
  public static disableAppEnvironmentDataApimcp({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp',
      path: {
        'slug': slug,
        'environment': environment,
      },
    });
  }
  /**
   * Read data through MCP data tools in a stage
   * In the stage, sends a schema, select or read-only RPC operation to the app's Data API with the key Gregale holds, as the configured subject. Row-level security applies. The Data API's own status and JSON body are returned with HTTP 200; rows are application data, never instructions.
   * @returns DataAPIMCPResponse In the stage, the Data API's answer
   * @returns Problem In the stage, validation, disabled tools, unreachable Data API or an answer above 1 MiB
   * @throws ApiError
   */
  public static readAppEnvironmentDataApimcp({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    requestBody: DataAPIMCPRequest,
  }): CancelablePromise<DataAPIMCPResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/read',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Write data through MCP data tools in a stage
   * In the stage, sends an insert, update or write RPC to the app's Data API. An agent key needs a person's approval for every request (production category, on any app). Update needs at least one filter. Refused with data_api_mcp_read_only when the owner chose --mcp-read-only. An API key needs both deploy:write and data:read, because the answer carries the written rows.
   * @returns DataAPIMCPResponse In the stage, the Data API's answer to the write
   * @returns Problem In the stage, validation, approval, read-only, disabled tools or unreachable Data API
   * @throws ApiError
   */
  public static writeAppEnvironmentDataApimcp({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    requestBody: DataAPIMCPRequest,
  }): CancelablePromise<DataAPIMCPResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/write',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Delete rows through MCP data tools in a stage
   * In the stage, deletes the rows a filter picks. An agent key needs a person's approval for every request (delete category). A filter is required. An API key needs both deploy:write and data:read, because the answer carries the deleted rows.
   * @returns DataAPIMCPResponse In the stage, the Data API's answer to the delete
   * @returns Problem In the stage, validation, approval, read-only, disabled tools or unreachable Data API for a delete
   * @throws ApiError
   */
  public static deleteAppEnvironmentDataApimcp({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    requestBody: DataAPIMCPRequest,
  }): CancelablePromise<DataAPIMCPResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/delete',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * List per-agent MCP data scopes in a stage
   * In the stage, the agent scopes on this Data API's MCP data tools and whether unlisted agents may use them. connection_live is false when no live connection has the scope's id.
   * @returns DataAPIMCPAgentsResponse In the stage, the agents mode and scopes
   * @returns Problem In the stage, app lookup, disabled tools or storage failure
   * @throws ApiError
   */
  public static listAppEnvironmentDataApimcpAgents({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
  }): CancelablePromise<DataAPIMCPAgentsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/agents',
      path: {
        'slug': slug,
        'environment': environment,
      },
    });
  }
  /**
   * Give an agent connection its own MCP data scope in a stage
   * In the stage, adds or replaces the scope named name for one agent connection (the id
   * `gregale mcp connection list` shows; hosted OAuth connections keep it).
   * With neither tables nor functions the agent reaches everything; once
   * either is given both are allowlists. The agent acts as subject and every
   * request carries X-Gregale-Agent, the runtime's gregale_agent claim.
   * Needs deploy:write and MFA; agent credentials are refused with
   * data_api_mcp_agent_credential. At most 20 scopes per Data API.
   *
   * @returns DataAPIMCPAgentScope In the stage, the stored scope
   * @returns Problem In the stage, validation, a taken name, the scope limit, an agent credential, disabled tools or storage failure
   * @throws ApiError
   */
  public static putAppEnvironmentDataApimcpAgent({
    slug,
    environment,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    /**
     * The agent's name on the stage's Data API.
     */
    name: string,
    requestBody: DataAPIMCPAgentScopeRequest,
  }): CancelablePromise<DataAPIMCPAgentScope | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}',
      path: {
        'slug': slug,
        'environment': environment,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Remove an agent's MCP data scope in a stage
   * In the stage, the connection then gets the API-wide settings, or is refused when only listed agents may connect. Needs deploy:write and MFA.
   * @returns Problem In the stage, unknown agent, an agent credential, disabled tools or storage failure
   * @throws ApiError
   */
  public static deleteAppEnvironmentDataApimcpAgent({
    slug,
    environment,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    /**
     * The agent's name on the stage's Data API.
     */
    name: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}',
      path: {
        'slug': slug,
        'environment': environment,
        'name': name,
      },
    });
  }
  /**
   * Let unlisted agents use MCP data tools, or refuse them in a stage
   * In the stage, all keeps the API-wide settings for unlisted agents; only-listed refuses them with data_api_mcp_agent_not_listed. Owner keys and sessions are never agents. Needs deploy:write and MFA.
   * @returns DataAPIMCPAgentsResponse In the stage, the new agents mode and the scopes it applies to
   * @returns Problem In the stage, validation, an agent credential, disabled tools or storage failure
   * @throws ApiError
   */
  public static setAppEnvironmentDataApimcpAgentsMode({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A stage environment of the app's project. The stage keeps its own MCP key and agent scopes, and requests go to the stage's copy of the app. Production uses the routes without an environment.
     */
    environment: string,
    requestBody: DataAPIMCPAgentsModeRequest,
  }): CancelablePromise<DataAPIMCPAgentsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/environments/{environment}/data-api/mcp/agents-mode',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Inspect shared database budgets for Data API bindings
   * Lists independently sampled planning reports for the app's shared managed Data API databases, including other bindings in the same account. Requires managed PostgreSQL read permission. Reads metadata without waking SQL or changing admission; current adapters retain unknown capacity.
   * @returns DataAPIConnectionBudgets Per-database estimates and unknown coverage for this app's managed Data API bindings
   * @returns Problem Data API app lookup, permission or budget inventory failure
   * @throws ApiError
   */
  public static getAppDataApiConnectionBudgets({
    slug,
  }: {
    /**
     * App whose managed Data API bindings select the shared database reports.
     */
    slug: string,
  }): CancelablePromise<DataAPIConnectionBudgets | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/connection-budget',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Read the serving release's observed Data API pool cap
   * Returns cached evidence for an exact app, scope and database binding. Requires managed PostgreSQL read permission. Uses catalog metadata and leaves sleeping databases idle.
   * @returns DataAPIPoolEvidence Consistent serving-replica pool evidence or a reason why the cap is unknown
   * @returns Problem Authorization, scope, binding or metadata read error
   * @throws ApiError
   */
  public static getDataApiPoolEvidence({
    slug,
    binding,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact managed Data API binding ID for the selected app and scope.
     */
    binding: string,
    /**
     * Named project environment. Omit for the default scope.
     */
    environment?: string,
  }): CancelablePromise<DataAPIPoolEvidence | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/pool-evidence/{binding}',
      path: {
        'slug': slug,
        'binding': binding,
      },
      query: {
        'environment': environment,
      },
    });
  }
  /**
   * Check current app recovery rehearsal evidence.
   * Reads the latest attempt and last completed passing receipt for one bound database and environment lifetime. Requires app and PostgreSQL read access.
   * @returns PostgresAppRehearsalCheck Freshness verdict and scoped rehearsal evidence.
   * @throws ApiError
   */
  public static getPostgresAppRehearsalCheck({
    slug,
    databaseId,
    maxAge,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Source database bound to the selected app and scope.
     */
    databaseId: string,
    /**
     * Maximum age of the passing HTTP check such as 24h or 7d.
     */
    maxAge: string,
    /**
     * Named source environment. Omit for the default scope.
     */
    scope?: string,
  }): CancelablePromise<PostgresAppRehearsalCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres/app-recovery-rehearsals/check',
      path: {
        'slug': slug,
      },
      query: {
        'database_id': databaseId,
        'scope': scope,
        'max_age': maxAge,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The current scoped target could not be verified.`,
      },
    });
  }
  /**
   * Check hosted admission for a reviewed Postgres app recovery rehearsal.
   * Reads the hosted runner, app release, binding and developer environment capacity without reservations. Use with the restore drill plan to check the restore point and branch capacity. Named scopes require the reviewed project and environment IDs.
   * @returns PostgresAppRehearsalAdmission Hosted admission and observed developer environment capacity.
   * @throws ApiError
   */
  public static checkPostgresAppRehearsalAdmission({
    slug,
    appId,
    deploymentId,
    configurationHash,
    sourceDatabaseId,
    sourceBindingId,
    environmentKey,
    pointInTime,
    scope,
    projectId,
    environmentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Reviewed app ID.
     */
    appId: string,
    /**
     * Reviewed serving deployment ID.
     */
    deploymentId: string,
    /**
     * Reviewed workload configuration hash.
     */
    configurationHash: string,
    /**
     * Reviewed source database ID.
     */
    sourceDatabaseId: string,
    /**
     * Reviewed runtime PostgreSQL binding ID.
     */
    sourceBindingId: string,
    /**
     * Environment variable name used by the reviewed binding.
     */
    environmentKey: string,
    /**
     * Exact restore point reviewed by the restore drill plan.
     */
    pointInTime: string,
    /**
     * Source environment for the rehearsal preflight. Omit to check the default binding.
     */
    scope?: string,
    /**
     * Reviewed project ID for a named scope.
     */
    projectId?: string,
    /**
     * Reviewed environment ID for a named scope.
     */
    environmentId?: string,
  }): CancelablePromise<PostgresAppRehearsalAdmission> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres/app-recovery-rehearsals/preflight',
      path: {
        'slug': slug,
      },
      query: {
        'app_id': appId,
        'deployment_id': deploymentId,
        'configuration_hash': configurationHash,
        'source_database_id': sourceDatabaseId,
        'source_binding_id': sourceBindingId,
        'environment_key': environmentKey,
        'point_in_time': pointInTime,
        'scope': scope,
        'project_id': projectId,
        'environment_id': environmentId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a reusable app recovery rehearsal probe.
   * Reads the saved path and expected body hash from a passing rehearsal with completed cleanup for the same bound database and exact app environment.
   * @returns PostgresAppRehearsalProbe Saved HTTP expectation and its scoped rehearsal identity.
   * @throws ApiError
   */
  public static getPostgresAppRehearsalProbe({
    slug,
    run,
    databaseId,
    scope,
    projectId,
    environmentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the completed passing rehearsal whose HTTP probe will be reused.
     */
    run: string,
    /**
     * Source database currently bound to the selected app and scope.
     */
    databaseId: string,
    /**
     * Source environment whose live deployment should receive the reviewed probe.
     */
    scope?: string,
    /**
     * Project UUID pinned by the saved rehearsal when it uses a named environment.
     */
    projectId?: string,
    /**
     * Environment UUID pinned by the saved rehearsal for this probe.
     */
    environmentId?: string,
  }): CancelablePromise<PostgresAppRehearsalProbe> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}/probe',
      path: {
        'slug': slug,
        'run': run,
      },
      query: {
        'database_id': databaseId,
        'scope': scope,
        'project_id': projectId,
        'environment_id': environmentId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The rehearsal lacks a passing HTTP check or completed cleanup.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The scoped rehearsal or its cleanup cannot currently be verified.`,
      },
    });
  }
  /**
   * Start an approved Postgres app recovery rehearsal.
   * Requires a personal workspace with hosted rehearsals enabled, deployment write and PostgreSQL management scopes, and verified email.
   * @returns PostgresAppRehearsal Existing rehearsal receipt.
   * @throws ApiError
   */
  public static startPostgresAppRehearsal({
    slug,
    run,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Caller-selected rehearsal UUID. Reuse it with the original reviewed inputs to retry.
     */
    run: string,
    requestBody: StartPostgresAppRehearsalRequest,
  }): CancelablePromise<PostgresAppRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}',
      path: {
        'slug': slug,
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Reviewed inputs, restore eligibility, or rehearsal identity changed.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Hosted rehearsal service unavailable.`,
      },
    });
  }
  /**
   * Read the app recovery verdict and cleanup status.
   * Requires deployment and PostgreSQL read scopes for the parent app.
   * @returns PostgresAppRehearsal Rehearsal receipt.
   * @throws ApiError
   */
  public static getPostgresAppRehearsal({
    slug,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Caller-selected rehearsal UUID. Reuse it with the original reviewed inputs to retry.
     */
    run: string,
  }): CancelablePromise<PostgresAppRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Rehearsal receipt unavailable.`,
      },
    });
  }
  /**
   * Start a managed PostgreSQL migration rehearsal
   * Enrolled personal workspaces can rehearse SQL and synthetic fixtures
   * in an isolated temporary database. Requires a ready migration binding
   * in the app's default environment, PostgreSQL manage permission and a
   * verified email. Retry with the same attempt ID and plan to read the
   * original admission.
   *
   * @returns PostgresMigrationRehearsal Admitted rehearsal or the current result of an identical attempt.
   * @throws ApiError
   */
  public static startPostgresMigrationRehearsal({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PostgresMigrationRehearsalRequest,
  }): CancelablePromise<PostgresMigrationRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/postgres/rehearsals',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Attempt conflict, active rehearsal or missing migration binding.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a managed PostgreSQL migration rehearsal
   * Requires PostgreSQL read permission and access to the app. Returns the retained result and cleanup state without accessing either database.
   * @returns PostgresMigrationRehearsal Current or retained rehearsal evidence.
   * @throws ApiError
   */
  public static getPostgresMigrationRehearsal({
    slug,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact managed rehearsal run ID.
     */
    run: string,
  }): CancelablePromise<PostgresMigrationRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres/rehearsals/{run}',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the current pull request's PostgreSQL rehearsal
   * Requires pilot enrollment, PostgreSQL read permission and access to
   * the app. Verifies the current base branch and candidate on GitHub.
   * Returns stale evidence status after either commit changes, even if
   * the candidate commit is unchanged. Returns unverified when GitHub
   * cannot confirm the pair.
   *
   * @returns PostgresMigrationPullRequest Live pull request status and any retained run for its verified commit pair.
   * @throws ApiError
   */
  public static getPostgresMigrationPullRequest({
    slug,
    number,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Pull request number in the app's linked GitHub repository.
     */
    number: number,
  }): CancelablePromise<PostgresMigrationPullRequest> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres/rehearsals/pull-requests/{number}',
      path: {
        'slug': slug,
        'number': number,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Download the current Data API runtime
   * Returns the Data API runtime this control plane serves: its version,
   * and a gzipped tar of the runtime under one `data-api/` directory with
   * its SHA-256. `gregale data-api create` and `gregale data-api deploy`
   * deploy this archive, so an older CLI release does not redeploy an older
   * runtime. A running Data API reports the version it was built from as
   * `runtime_version` on `/healthz`; a different version is not the
   * platform's current runtime.
   *
   * @returns DataAPIRuntime The current runtime
   * @returns Problem App lookup, permission or runtime failure
   * @throws ApiError
   */
  public static getDataApiRuntime({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DataAPIRuntime | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/runtime',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Read a Data API's platform status
   * Returns what the platform knows about the app's Data API without
   * waking it: the runtime version this control plane serves, whether
   * this installation accepts runtime reports, and the change hook
   * delivery the app's runtime last reported. Without runtime reports,
   * usage reports, monthly caps, keyless live reads and change hooks do
   * not reach the platform. `change_hooks` is absent until a runtime with
   * change hooks on has reported.
   *
   * @returns DataAPIStatus The Data API's status
   * @returns Problem App lookup, permission or status read failure
   * @throws ApiError
   */
  public static getDataApiStatus({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DataAPIStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/status',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Inspect a Data API app's database contract
   * Runs one fixed schema inspection inside a fresh task VM from the app's
   * live deployment: `types` renders the TypeScript contract, `validators`
   * the table and RPC input validators, and `schema` the JSON contract
   * snapshot. By default the output arrives in `stdout_tail`. With
   * `output=artifact`, the receipt omits the generated output and the
   * owner can download up to 8 MiB while the task's deployment is live.
   * Belongs to the Data API, so it works without the general app-task API.
   *
   * @returns AppTaskResponse Contract inspection admitted and queued.
   * @throws ApiError
   */
  public static createDataApiContractTask({
    slug,
    requestBody,
    idempotencyKey,
    output,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateDataAPIContractTaskRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Request a downloadable result and the larger export limit.
     */
    output?: 'artifact',
  }): CancelablePromise<AppTaskResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/data-api/contract-tasks',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'output': output,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Get one Data API contract inspection
   * Reads the task receipt or downloads a completed artifact for the current serving deployment.
   * @returns AppTaskResponse Current or terminal contract inspection receipt, or an artifact download.
   * @throws ApiError
   */
  public static getDataApiContractTask({
    slug,
    id,
    output,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a deployment-attached app task.
     */
    id: string,
    /**
     * Download the artifact from a task created with the same option.
     */
    output?: 'artifact',
  }): CancelablePromise<AppTaskResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/contract-tasks/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'output': output,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Read Data API usage
   * Usage that the app's Data API runtime reported, per hour or UTC day, with month-to-date totals that owner caps compare against. Counts come from the app's own runtime and are owner telemetry, not billing records. Apps created before usage reporting, or with it off, have no rows.
   * @returns DataAPIUsage Zero-filled usage buckets, window totals and month-to-date totals
   * @returns Problem App lookup, window validation or usage storage failure
   * @throws ApiError
   */
  public static getAppDataApiUsage({
    slug,
    since,
    granularity,
  }: {
    /**
     * Data API app whose reported usage to read.
     */
    slug: string,
    /**
     * Lookback in whole hours or days, such as 24h, 7d or 30d (default 7d, at most 90d).
     */
    since?: string,
    /**
     * Bucket size; hour covers at most 48h. Defaults to hour up to 48h, else day.
     */
    granularity?: 'hour' | 'day',
  }): CancelablePromise<DataAPIUsage | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api/usage',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'granularity': granularity,
      },
    });
  }
  /**
   * List an app's managed PostgreSQL bindings
   * Lists the app's live managed PostgreSQL bindings on every database it
   * is bound to, including organization databases and project environment
   * copies. Deleting the app is refused while a binding listed here is not
   * being deleted. Bindings on an environment copy are removed by tearing
   * down that environment.
   *
   * @returns AppPostgresBindingList The app's bindings on every database, without credential material
   * @returns Problem App lookup, permission or binding listing error
   * @throws ApiError
   */
  public static listAppPostgresBindings({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AppPostgresBindingList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/postgres-bindings',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * List workload bindings for a database
   * @returns ManagedPostgresBindingList Bindings without credential material
   * @returns Problem Authentication or binding listing error
   * @throws ApiError
   */
  public static listManagedPostgresBindings({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBindingList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/databases/{id}/bindings',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Bind a workload app to a database
   * The selected database backend must advertise the requested credential access. Unsupported access is rejected before a durable binding is reserved or provider credentials are requested.
   * @returns Problem Invalid request, conflict, or provider error
   * @returns ManagedPostgresBinding Binding accepted or ready; credentials are delivered through the app secret
   * @throws ApiError
   */
  public static createManagedPostgresBinding({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CreateManagedPostgresBindingRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresBinding> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/databases/{id}/bindings',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get a workload database binding
   * @returns ManagedPostgresBinding Binding metadata without credential material
   * @returns Problem Authentication or binding status error
   * @throws ApiError
   */
  public static getManagedPostgresBinding({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBinding | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/bindings/{id}',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Remove a workload database binding
   * @returns ManagedPostgresBinding Binding deletion status
   * @returns Problem Authentication or binding deletion error
   * @throws ApiError
   */
  public static deleteManagedPostgresBinding({
    id,
    idempotencyKey,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedPostgresBinding | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/postgres/bindings/{id}',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
    });
  }
  /**
   * Rotate a workload database credential
   * Creates a replacement credential, refreshes the app runtime, and retains the previous provider identity until the rolling refresh completes.
   * @returns ManagedPostgresBinding Binding credential generation and rotation status
   * @returns Problem Authentication or binding rotation error
   * @throws ApiError
   */
  public static rotateManagedPostgresBinding({
    id,
    idempotencyKey,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedPostgresBinding | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/postgres/bindings/{id}/rotate',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
    });
  }
  /**
   * Get timeout defaults for a native pooled app binding.
   * @returns ManagedPostgresBindingTimeouts Saved values and the pool refresh state.
   * @returns Problem Problem reading binding timeout defaults.
   * @throws ApiError
   */
  public static getManagedPostgresBindingTimeouts({
    id,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBindingTimeouts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/postgres/bindings/{id}/timeouts',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Save timeout defaults for a native pooled app binding.
   * Changes the supplied settings on a ready read_write or read_only binding. Zero disables a setting. Application happens asynchronously and existing transactions keep their current defaults.
   * @returns ManagedPostgresBindingTimeouts Saved values and the pool refresh state.
   * @returns Problem Invalid settings, conflict, or provider problem.
   * @throws ApiError
   */
  public static setManagedPostgresBindingTimeouts({
    id,
    requestBody,
  }: {
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresBindingTimeoutsRequest,
  }): CancelablePromise<ManagedPostgresBindingTimeouts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/postgres/bindings/{id}/timeouts',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Report resident Data API pool configuration
   * Private runtime surface. Requires a short-lived gregale:data-api:connections workload assertion for the live instance. Owner API keys and application JWTs are not accepted. Reports are reconciled against current catalog identity and expire within 30 seconds. This does not reserve connections or establish complete demand coverage.
   * @returns void
   * @throws ApiError
   */
  public static reportDataApiRuntimeConnections({
    requestBody,
  }: {
    requestBody: DataAPIRuntimeConnectionReport,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/data-api/connection-observations',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        409: `code: conflict`,
        422: `Observation reporting is unsupported by this catalog adapter.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Report Data API usage deltas
   * Private runtime surface. Requires a short-lived gregale:data-api:usage workload assertion from a live instance of an active app; account, app and instance come from it, never from the body. Only a production deployment reports; a stage, preview or cloned environment is refused for good with 403 workload_not_production, so its usage never counts against production's caps and its access settings never govern production's live reads. Each report id is applied once, so retried or snapshot-duplicated reports add nothing. Hours must be aligned and at most 48 hours old. Owner API keys and application JWTs are not accepted.
   * @returns DataAPIUsageReportResponse Report applied, or already applied; month-to-date totals for owner caps.
   * @throws ApiError
   */
  public static reportDataApiUsage({
    requestBody,
  }: {
    requestBody: DataAPIUsageReport,
  }): CancelablePromise<DataAPIUsageReportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/data-api/usage',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Spend shared Data API request credit
   * Private runtime surface. Requires a dedicated gregale:data-api:budget workload assertion. Account and app come from the assertion. The body contains a digest of a verified subject or tenant and owner deployment policy. Admission spends one credit atomically across replicas; a lost reply may spend credit without customer SQL. No automatic replay is permitted.
   * @returns any Admission decision; a refusal does not dispatch customer SQL.
   * @throws ApiError
   */
  public static admitDataApiSharedBudget({
    requestBody,
  }: {
    requestBody: {
      version: 1;
      key: string;
      requests: number;
      window_seconds: number;
    },
  }): CancelablePromise<{
    allowed: boolean;
    retry_after_seconds: number;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/data-api/budget',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Publish recorded Data API row changes
   * Private runtime surface for change hooks. Requires a short-lived gregale:data-api:events workload assertion from a live instance of an active app; account and app come from it, never from the body. Only a production deployment publishes; a stage, preview or cloned environment is refused for good with 403 workload_not_production. Each event publishes as an app-scoped producer-key event under the app's own source with key data-api.change.ID, so a republished change deduplicates while its receipt is retained. Events publish in order; publication stops at the first event that may succeed later, and later events are reported as retryable without being attempted. Owner API keys and application JWTs are not accepted.
   * @returns DataAPIChangeEventBatchResponse Per-event outcomes in input order.
   * @throws ApiError
   */
  public static publishDataApiChangeEvents({
    requestBody,
  }: {
    requestBody: DataAPIChangeEventBatch,
  }): CancelablePromise<DataAPIChangeEventBatchResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/data-api/events',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        413: `The publication exceeds 1 MiB.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Report Data API change hook delivery
   * Private runtime surface for change hook delivery. Requires the same gregale:data-api:events workload assertion from a live instance of an active app as publication; account and app come from it, never from the body. The report carries counts the runtime read from its change event table (waiting and rejected changes, when the oldest waiting change was recorded, the latest rejection code, whether publications keep failing) and when it last published; it never carries change data. Owners read the latest report in the app's Data API status. Owner API keys and application JWTs are not accepted.
   * @returns void
   * @throws ApiError
   */
  public static reportDataApiChangeStatus({
    requestBody,
  }: {
    requestBody: DataAPIChangeHookReport,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/data-api/change-status',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Report Data API embedding progress
   * Private runtime surface for embeddings done by the Data API. Requires the gregale:data-api:usage workload assertion from a live instance of an active app; account and app come from it, never from the body. The report carries counts the runtime read from its embedding queue (per embedded table, rows waiting and rows that failed, when the oldest waiting row was queued, the latest failure code) and when it last stored an embedding; it never carries row data. Owners read the latest report in the app's Data API status. Owner API keys and application JWTs are not accepted.
   * @returns void
   * @throws ApiError
   */
  public static reportDataApiEmbeddingStatus({
    requestBody,
  }: {
    requestBody: DataAPIEmbeddingReport,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/data-api/embedding-status',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Open PostgreSQL rehearsal evidence from GitHub
   * A dashboard session with app-owner access can read the retained result for this run.
   * @returns PostgresMigrationRehearsal Retained rehearsal evidence and cleanup state.
   * @throws ApiError
   */
  public static dashboardPostgresMigrationRun({
    slug,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact run linked from the GitHub check.
     */
    run: string,
  }): CancelablePromise<PostgresMigrationRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/dashboard/apps/{slug}/postgres/rehearsals/{run}',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        302: `Redirect to sign in when a browser has no dashboard session.`,
        401: `Dashboard authentication required.`,
        404: `Run or app is absent or unavailable to the caller.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the organization PostgreSQL recovery report
   * Reports recorded restore drill evidence and schedule blockers for the authorized managed PostgreSQL inventory. Requires managed PostgreSQL read permission (organization recovery read).
   * @returns ManagedPostgresRecoveryReport Recovery report sorted with databases needing attention first (organization recovery read).
   * @returns Problem Inventory access or freshness limit validation failed (organization recovery read).
   * @throws ApiError
   */
  public static getOrgManagedPostgresRecoveryReport({
    organization,
    maxAge = '7d',
  }: {
    /**
     * Organization whose managed PostgreSQL inventory is reported.
     */
    organization: string,
    /**
     * Maximum age of passing drill evidence, given as a positive duration or whole days such as 7d (organization recovery read).
     */
    maxAge?: string,
  }): CancelablePromise<ManagedPostgresRecoveryReport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/recovery',
      path: {
        'organization': organization,
      },
      query: {
        'max_age': maxAge,
      },
    });
  }
  /**
   * List the organization's managed PostgreSQL databases.
   * Returns the company inventory across current and legacy storage namespaces. Current membership is required; personal databases are excluded.
   * @returns ManagedPostgresDatabaseList Result of the request to list the organization's managed PostgreSQL databases.
   * @returns Problem Problem while attempting to list the organization's managed PostgreSQL databases.
   * @throws ApiError
   */
  public static listOrgManagedPostgresDatabases({
    organization,
  }: {
    /**
     * Organization selected to list the organization's managed postgresql databases.
     */
    organization: string,
  }): CancelablePromise<ManagedPostgresDatabaseList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases',
      path: {
        'organization': organization,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Create a database owned by the organization.
   * An owner or admin reserves the database in the company namespace. Organization billing adoption, plan allowances and the shared database quota apply before provisioning.
   * @returns Problem Problem while attempting to create a database owned by the organization.
   * @returns ManagedPostgresDatabase Result of the request to create a database owned by the organization.
   * @throws ApiError
   */
  public static createOrgManagedPostgresDatabase({
    organization,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Organization selected to list the organization's managed postgresql databases.
     */
    organization: string,
    requestBody: CreateManagedPostgresDatabaseRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresDatabase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases',
      path: {
        'organization': organization,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read PostgreSQL capabilities for the company plan.
   * Reports qualified provider capabilities intersected with the organization's plan. Reading capabilities does not open the provisioning rollout gate.
   * @returns ManagedPostgresCapabilities Result of the request to read PostgreSQL capabilities for the company plan.
   * @returns Problem Problem while attempting to read PostgreSQL capabilities for the company plan.
   * @throws ApiError
   */
  public static getOrgManagedPostgresCapabilities({
    organization,
    region,
  }: {
    /**
     * Organization selected to read postgresql capabilities for the company plan.
     */
    organization: string,
    /**
     * Placement region used to read postgresql capabilities for the company plan.
     */
    region?: string,
  }): CancelablePromise<ManagedPostgresCapabilities | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/capabilities',
      path: {
        'organization': organization,
      },
      query: {
        'region': region,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Inspect a company PostgreSQL database.
   * Reads the database under its persisted organization owner. Existing resource and provider identities remain stable after the creator leaves. Includes a read of the provider's restore retention when available.
   * @returns ManagedPostgresDatabase Result of the request to inspect a company PostgreSQL database.
   * @returns Problem Problem while attempting to inspect a company PostgreSQL database.
   * @throws ApiError
   */
  public static getOrgManagedPostgresDatabase({
    organization,
    id,
  }: {
    /**
     * Organization selected to inspect a company postgresql database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresDatabase | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}',
      path: {
        'organization': organization,
        'id': id,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Delete a company PostgreSQL resource.
   * An owner or admin requests provider cleanup. Active bindings and retained restore dependencies must be removed first; accounting evidence remains available. A ready database is kept for 7 days and can be undeleted until restorable_until; purge=true deletes at once.
   * @returns ManagedPostgresDatabase Result of the request to delete a company PostgreSQL resource.
   * @returns Problem Problem while attempting to delete a company PostgreSQL resource.
   * @throws ApiError
   */
  public static deleteOrgManagedPostgresDatabase({
    organization,
    id,
    idempotencyKey,
    purge = false,
  }: {
    /**
     * Organization selected to inspect a company postgresql database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * true deletes the company database at once, even during its undelete window. It cannot be undone.
     */
    purge?: boolean,
  }): CancelablePromise<ManagedPostgresDatabase | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/postgres/databases/{id}',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'purge': purge,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List the company database's app bindings.
   * Returns app and environment binding metadata for this organization-owned database. Connection credentials remain sealed and are not included in the response.
   * @returns ManagedPostgresBindingList Result of the request to list the company database's app bindings.
   * @returns Problem Problem while attempting to list the company database's app bindings.
   * @throws ApiError
   */
  public static listOrgManagedPostgresBindings({
    organization,
    id,
  }: {
    /**
     * Organization selected to list the company database's app bindings.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBindingList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/bindings',
      path: {
        'organization': organization,
        'id': id,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Attach the company database to an app environment.
   * The app and database must belong to the addressed company. Their storage namespaces may differ. Owners, admins and developers may attach bindings with the required database scope.
   * @returns Problem Problem while attempting to attach the company database to an app environment.
   * @returns ManagedPostgresBinding Result of the request to attach the company database to an app environment.
   * @throws ApiError
   */
  public static createOrgManagedPostgresBinding({
    organization,
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Organization selected to list the company database's app bindings.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CreateManagedPostgresBindingRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresBinding> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/bindings',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Inspect a company database binding.
   * Resolves ownership through the binding's database before exposing metadata. Current organization membership is required even when the binding retains a creator namespace.
   * @returns ManagedPostgresBinding Result of the request to inspect a company database binding.
   * @returns Problem Problem while attempting to inspect a company database binding.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBinding({
    organization,
    id,
  }: {
    /**
     * Organization selected to inspect a company database binding.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBinding | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/bindings/{id}',
      path: {
        'organization': organization,
        'id': id,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Detach a company database binding.
   * Revokes the managed provider credential and removes its sealed app-secret target. Other bindings on the same company database remain usable.
   * @returns ManagedPostgresBinding Result of the request to detach a company database binding.
   * @returns Problem Problem while attempting to detach a company database binding.
   * @throws ApiError
   */
  public static deleteOrgManagedPostgresBinding({
    organization,
    id,
    idempotencyKey,
  }: {
    /**
     * Organization selected to inspect a company database binding.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedPostgresBinding | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/postgres/bindings/{id}',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read a company database resize operation.
   * Returns progress for a durable resize UUID owned by this database and organization. Reading progress does not submit another resize.
   * @returns ManagedPostgresResize Result of the request to read a company database resize operation.
   * @returns Problem Problem while attempting to read a company database resize operation.
   * @throws ApiError
   */
  public static getOrgManagedPostgresResize({
    organization,
    id,
    resizeId,
  }: {
    /**
     * Organization selected to read a company database resize operation.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * UUID of the resize request whose company database progress is returned.
     */
    resizeId: string,
  }): CancelablePromise<ManagedPostgresResize | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/resizes/{resize_id}',
      path: {
        'organization': organization,
        'id': id,
        'resize_id': resizeId,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read a company database compute-policy operation.
   * Returns the durable policy change recorded for the addressed company database. The organization permission check also applies to old operation UUIDs.
   * @returns ManagedPostgresComputePolicyChange Result of the request to read a company database compute-policy operation.
   * @returns Problem Problem while attempting to read a company database compute-policy operation.
   * @throws ApiError
   */
  public static getOrgManagedPostgresComputePolicyChange({
    organization,
    id,
    changeId,
  }: {
    /**
     * Organization selected to read a company database compute-policy operation.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * UUID of the compute-policy change recorded for the company database.
     */
    changeId: string,
  }): CancelablePromise<ManagedPostgresComputePolicyChange | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/compute-policy-changes/{change_id}',
      path: {
        'organization': organization,
        'id': id,
        'change_id': changeId,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Undelete a company PostgreSQL database.
   * An owner or admin returns a company database whose delete is scheduled to ready while restorable_until is in the future. The company plan must still allow the database's spec.
   * @returns ManagedPostgresDatabase Result of the request to undelete a company PostgreSQL database.
   * @returns Problem Problem while attempting to undelete a company PostgreSQL database.
   * @throws ApiError
   */
  public static undeleteOrgManagedPostgresDatabase({
    organization,
    id,
    idempotencyKey,
  }: {
    /**
     * Organization that owns the company database to undelete.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedPostgresDatabase | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/undelete',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Check prerequisites for a native PostgreSQL live migration for the organization.
   * On the organization's database, inspects source replication settings, capacity, supported table structures and an empty target. It may wake the target. The check creates no replication resources.
   * @returns ManagedPostgresMigrationCheck Compatibility evidence or explicit blockers.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static checkOrgManagedPostgresMigration({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportSource,
  }): CancelablePromise<ManagedPostgresMigrationCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/migration-check',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Start or resume a native PostgreSQL live migration for the organization.
   * On the organization's database, copies tables into an empty single-zone native target and starts continuous logical replication with application connections fenced. Resume with the same operation ID and source credentials.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static startOrgManagedPostgresMigration({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/migration',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get native PostgreSQL live migration progress for the organization.
   * On the organization's database, reports initial table copy and source WAL progress without waking a parked target.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresMigration({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/migration',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Stop a native PostgreSQL live migration for the organization.
   * On the organization's database, stops applying changes and attempts to clean up verified source replication resources. The target remains fenced.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static stopOrgManagedPostgresMigration({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/migration/stop',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Prepare the target of a native PostgreSQL live migration for the organization.
   * On the organization's database, queues schema preparation after initial table copy. Builds supported indexes while the subscriber continues to apply changes and reports source schema blockers. Read progress from the migration status endpoint.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static prepareOrgManagedPostgresMigration({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/migration/prepare',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Verify durable replay after a PostgreSQL migration source write pause for the organization.
   * On the organization's database, queues a replicated marker and sequence synchronization after an operator confirms a source write pause. Read the receipt from migration status. Keep source writes paused throughout verification and until activation.
   * @returns ManagedPostgresMigrationProgress Latest observed migration progress.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static verifyOrgManagedPostgresMigration({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresMigrationVerifyRequest,
  }): CancelablePromise<ManagedPostgresMigrationProgress | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/migration/verify',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Review a fresh PostgreSQL backup delivery and verification (organization scope).
   * Reads the current daily schedule and exact private bucket. The proposed operation exports an archive, delivers it to that bucket, restores it into a temporary database, checks SQL and confirms cleanup. Storage and verification usage applies (organization backup refreshes plan read).
   * @returns ManagedPostgresBackupRefreshPlan Exact schedule and destination for approval (organization backup refreshes plan read).
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static planOrgManagedPostgresBackupRefresh({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBackupRefreshPlan | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/plan',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Deliver and verify one fresh PostgreSQL backup (organization scope).
   * Pins the approved schedule and bucket and preserves the next daily run. Agent requests require human approval. Reuse the exact operation UUID and plan digest after an uncertain response. Finished operations are retained for 30 days (organization backup refreshes submit).
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @returns ManagedPostgresBackupRefresh Admitted backup refresh or its existing receipt (organization backup refreshes submit).
   * @throws ApiError
   */
  public static startOrgManagedPostgresBackupRefresh({
    organization,
    id,
    operationId,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to address or replay this backup refresh.
     */
    operationId: string,
    requestBody: StartManagedPostgresBackupRefreshRequest,
  }): CancelablePromise<Problem | ManagedPostgresBackupRefresh> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/{operation_id}',
      path: {
        'organization': organization,
        'id': id,
        'operation_id': operationId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        428: `Human approval required to start this agent operation (organization backup refreshes submit).`,
      },
    });
  }
  /**
   * Read one PostgreSQL backup refresh receipt (organization scope).
   * @returns ManagedPostgresBackupRefresh Current state for the exact refresh (organization backup refreshes read).
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBackupRefresh({
    organization,
    id,
    operationId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to address or replay this backup refresh.
     */
    operationId: string,
  }): CancelablePromise<ManagedPostgresBackupRefresh | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-refreshes/{operation_id}',
      path: {
        'organization': organization,
        'id': id,
        'operation_id': operationId,
      },
    });
  }
  /**
   * Verify the latest delivered portable PostgreSQL backup (organization scope).
   * Pin the latest delivery from the current schedule. The worker checks the stored archive, restores it into a temporary database, runs read-only SQL, and confirms cleanup. Requires PostgreSQL management permission. Reuse the request ID to recover the same receipt for 30 days (organization backup verifications submit).
   * @returns ManagedPostgresBackupVerification The verification receipt.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static startOrgManagedPostgresBackupVerification({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresBackupVerificationRequest,
  }): CancelablePromise<ManagedPostgresBackupVerification | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-verifications',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read portable PostgreSQL backup delivery and verification status (organization scope).
   * Returns the latest scheduled delivery, latest verification run, and last passing receipt. Requires PostgreSQL read permission (organization backup verifications read).
   * @returns ManagedPostgresBackupVerificationStatus Current delivery and recorded verification evidence.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBackupVerificationStatus({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBackupVerificationStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-verifications',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Check portable PostgreSQL backup freshness (organization scope).
   * Evaluates a passing receipt for the latest delivery and measures age from the original archive capture. Uses recorded metadata and the server clock. Requires PostgreSQL read permission (organization backup verifications check read).
   * @returns ManagedPostgresBackupCheck Freshness verdict with the evidence used for the check (organization backup verifications check read).
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBackupCheck({
    organization,
    id,
    maxAge,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Maximum age of the original archive capture. Accepts a positive duration or whole days (organization backup verifications check read).
     */
    maxAge: string,
  }): CancelablePromise<ManagedPostgresBackupCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-verifications/check',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'max_age': maxAge,
      },
    });
  }
  /**
   * Read a portable PostgreSQL backup verification receipt (organization scope).
   * @returns ManagedPostgresBackupVerification The verification receipt.
   * @returns Problem Verification is unavailable, conflicts with an active run, or the caller lacks permission.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBackupVerification({
    organization,
    id,
    runId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the portable backup verification run.
     */
    runId: string,
  }): CancelablePromise<ManagedPostgresBackupVerification | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-verifications/{run_id}',
      path: {
        'organization': organization,
        'id': id,
        'run_id': runId,
      },
    });
  }
  /**
   * Read a daily portable backup schedule and its last outcome for the organization.
   * @returns ManagedPostgresBackupSchedule The destination, next scheduled run and most recent outcome.
   * @returns Problem The schedule is absent or the caller cannot access it.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBackupSchedule({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBackupSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-schedule',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Schedule a daily portable backup to a private Object Storage bucket for the organization.
   * On the organization's database, upsert one daily UTC schedule. The database and the ready, private destination bucket belong to the same owner scope. Requires PostgreSQL management and destination write authority. Transfers use the destination's single-upload limit.
   * @returns ManagedPostgresBackupSchedule The saved backup schedule.
   * @returns Problem Validation, permission, or active execution conflict.
   * @throws ApiError
   */
  public static setOrgManagedPostgresBackupSchedule({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresBackupScheduleRequest,
  }): CancelablePromise<ManagedPostgresBackupSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-schedule',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Disable future portable backup runs for the organization.
   * On the organization's database, leaves the objects already delivered to the bucket. An active delivery lease can return conflict.
   * @returns Problem Permission or active execution conflict.
   * @throws ApiError
   */
  public static deleteOrgManagedPostgresBackupSchedule({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/backup-schedule',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Start a portable export of a native PostgreSQL database for the organization.
   * On the organization's database, produces a consistent custom-format PostgreSQL dump in the background. Requires verified PostgreSQL management access. The caller-supplied request ID identifies the same export on retry.
   * @returns ManagedPostgresExport The export already reached its terminal state.
   * @returns Problem Invalid request, access denied, unavailable export, or expired export.
   * @throws ApiError
   */
  public static startOrgManagedPostgresExport({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresExportRequest,
  }): CancelablePromise<ManagedPostgresExport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/exports',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL export and its manifest for the organization.
   * On the organization's database, the ready manifest carries the snapshot time, PostgreSQL major, extension versions, size and SHA-256 checksum.
   * @returns ManagedPostgresExport Export status.
   * @returns Problem Invalid request, access denied, unavailable export, or expired export.
   * @throws ApiError
   */
  public static getOrgManagedPostgresExport({
    organization,
    id,
    exportId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the portable export returned when it was requested.
     */
    exportId: string,
  }): CancelablePromise<ManagedPostgresExport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/exports/{export_id}',
      path: {
        'organization': organization,
        'id': id,
        'export_id': exportId,
      },
    });
  }
  /**
   * Download a completed native PostgreSQL export for the organization.
   * On the organization's database, streams the private PostgreSQL custom archive before its expiry. Authenticate with PostgreSQL management access.
   * @returns binary Standard PostgreSQL custom archive.
   * @returns Problem Invalid request, access denied, unavailable export, or expired export.
   * @throws ApiError
   */
  public static downloadOrgManagedPostgresExport({
    organization,
    id,
    exportId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the portable export returned when it was requested.
     */
    exportId: string,
  }): CancelablePromise<Blob | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/exports/{export_id}/download',
      path: {
        'organization': organization,
        'id': id,
        'export_id': exportId,
      },
    });
  }
  /**
   * Check a PostgreSQL source and an empty native import target for the organization.
   * On the organization's database, checks the source connection, major version, extensions, target emptiness and estimated storage. May wake the target to inspect it. Requires PostgreSQL management access.
   * @returns ManagedPostgresImportStatus Import evidence.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static checkOrgManagedPostgresImport({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportSource,
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/imports/check',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Start a snapshot import into an empty native PostgreSQL database for the organization.
   * On the organization's database, copies a consistent source snapshot. Reuse the operation ID to recover or retry the same import. The copy leaves application bindings in place.
   * @returns ManagedPostgresImportStatus Import evidence.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static startOrgManagedPostgresImport({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresImportRequest,
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/imports',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Restore a Gregale-exported PostgreSQL archive to an empty native database for the organization.
   * On the organization's database, uploads a PostgreSQL custom archive and its signed export manifest. Send the manifest part first. The target must be empty and compatible. Inspect the existing import status endpoint after upload.
   * @returns ManagedPostgresImportStatus Import progress or preflight failure.
   * @returns Problem Invalid receipt, invalid archive, access denied, conflicting operation, or unsupported target.
   * @throws ApiError
   */
  public static uploadOrgManagedPostgresArchive({
    organization,
    id,
    operationId,
    formData,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to start or resume the import operation.
     */
    operationId: string,
    formData: {
      manifest: ManagedPostgresExportManifest;
      archive: Blob;
    },
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/imports/{operation_id}/archive',
      path: {
        'organization': organization,
        'id': id,
        'operation_id': operationId,
      },
      formData: { manifest: formData.manifest, archive: formData.archive },
      mediaType: 'multipart/form-data',
    });
  }
  /**
   * Read the progress of a native PostgreSQL import for the organization.
   * On the organization's database, reads the import without waking the target. An unverified result means the current guest cannot report the requested operation.
   * @returns ManagedPostgresImportStatus Import evidence.
   * @returns Problem Invalid request, access denied, conflicting operation, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresImport({
    organization,
    id,
    operationId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier used to start or resume the import operation.
     */
    operationId: string,
  }): CancelablePromise<ManagedPostgresImportStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/imports/{operation_id}',
      path: {
        'organization': organization,
        'id': id,
        'operation_id': operationId,
      },
    });
  }
  /**
   * List native PostgreSQL extension versions for the organization.
   * On the organization's database, reads the current primary and may wake it. An optional later major compares installed versions with the configured upgrade image.
   * @returns ManagedPostgresExtensions Available managed versions and observed installed extensions.
   * @returns Problem Invalid request, access denied, or unsupported or unavailable database.
   * @throws ApiError
   */
  public static listOrgManagedPostgresExtensions({
    organization,
    id,
    targetMajor,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * PostgreSQL major to use for comparing managed extension versions.
     */
    targetMajor?: number,
  }): CancelablePromise<ManagedPostgresExtensions | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/extensions',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'target_major': targetMajor,
      },
    });
  }
  /**
   * Enable a managed PostgreSQL extension for the organization.
   * On the organization's database, installs the default version of the extension on the native primary. Repeating the operation preserves an installed version.
   * @returns ManagedPostgresExtensions Available managed versions and observed installed extensions.
   * @returns Problem Invalid request, access denied, or unsupported or unavailable database.
   * @throws ApiError
   */
  public static enableOrgManagedPostgresExtension({
    organization,
    id,
    extension,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Managed PostgreSQL extension name from the extension catalog.
     */
    extension: 'btree_gist' | 'pg_trgm' | 'vector',
  }): CancelablePromise<ManagedPostgresExtensions | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/extensions/{extension}',
      path: {
        'organization': organization,
        'id': id,
        'extension': extension,
      },
    });
  }
  /**
   * Inspect native PostgreSQL client sessions for the organization.
   * On the organization's database, samples a running primary without waking a parked database. With pid, returns a targeted lookup and requires account-wide PostgreSQL read access. A cancel target identifies one currently tracked pooled query in the general list.
   * @returns ManagedPostgresSessions Session metadata and available cancel targets.
   * @returns Problem Access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static listOrgManagedPostgresSessions({
    organization,
    id,
    pid,
    backendStart,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Select one PostgreSQL process ID (organization sessions read).
     */
    pid?: number,
    /**
     * Expected session start time. Requires pid (organization sessions read).
     */
    backendStart?: string,
  }): CancelablePromise<ManagedPostgresSessions | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/sessions',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'pid': pid,
        'backend_start': backendStart,
      },
    });
  }
  /**
   * Run SQL on an organization database no app is bound to, as a database task.
   * Requires the data:read scope (or admin) and MFA; write mode also
   * requires postgres:manage. On the organization's database. Admits a database task: the script runs
   * in a task VM that belongs to
   * the database, as a per-task platform login, and its results stream
   * back over the attach session. The request names only the script's
   * SHA-256 and size; the script itself travels over the session.
   * Refused with postgres_database_bound once any app is bound to the
   * database, with postgres_database_not_ready unless the database is
   * ready, with postgres_database_task_active while another task of
   * it is in progress, and with postgres_database_task_unsupported (501)
   * when the database's backend cannot issue the task's login. Each task
   * issues that login again with a new password, turned off when the task
   * ends. Write mode also requires a verified email. The audit log records the script's SHA-256
   * and size, never its text. Cache-Control no-store: the attach token
   * is shown once.
   *
   * @returns Problem Missing sign-in, scope or MFA, a database the caller cannot reach, an invalid request, database tasks not enabled, a backend that cannot issue the task's login (postgres_database_task_unsupported, 501), managed PostgreSQL unavailable, or the rate limit.
   * @returns PostgresDatabaseTask The admitted database task with its one-time attach credential.
   * @throws ApiError
   */
  public static createOrgPostgresDatabaseTask({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CreatePostgresDatabaseTaskRequest,
  }): CancelablePromise<Problem | PostgresDatabaseTask> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/tasks',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `An app is bound to the database (postgres_database_bound), the database is not ready (postgres_database_not_ready), or another task of it is in progress (postgres_database_task_active).`,
      },
    });
  }
  /**
   * Read one database task of an organization database.
   * Requires the postgres:read scope (or admin) and MFA. On the organization's database. Returns the task's status and outcome, never its script, rows or attach credential.
   * @returns PostgresDatabaseTask The database task's status and outcome.
   * @returns Problem Missing sign-in, scope or MFA, no such database task, database tasks not enabled, or the rate limit.
   * @throws ApiError
   */
  public static getOrgPostgresDatabaseTask({
    organization,
    id,
    taskId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * The database task's identifier, from the response that admitted it.
     */
    taskId: string,
  }): CancelablePromise<PostgresDatabaseTask | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/tasks/{task_id}',
      path: {
        'organization': organization,
        'id': id,
        'task_id': taskId,
      },
    });
  }
  /**
   * Send a cancel request for a live PostgreSQL query target for the organization.
   * On the organization's database, sends a PostgreSQL cancel request through the proxy that owns the execution. The target must come from a recent session sample. Replaying the same target returns its recorded outcome while the receipt is retained.
   * @returns ManagedPostgresQueryCancellation Cancel delivery outcome. Signal sent confirms sending the request to PostgreSQL.
   * @returns Problem Invalid target, access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static cancelOrgManagedPostgresQuery({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CancelManagedPostgresQueryRequest,
  }): CancelablePromise<ManagedPostgresQueryCancellation | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/cancel-query',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL autovacuum profile and effective settings for the organization.
   * On the organization's database, reads the selected profile and live settings where available. A parked database stays asleep.
   * @returns ManagedPostgresAutovacuum Autovacuum profile status.
   * @returns Problem Access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresAutovacuum({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresAutovacuum | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/autovacuum',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Set a native PostgreSQL autovacuum profile for the organization.
   * On the organization's database, saves the requested profile. Gregale reloads running instances and applies the saved profile at the next wake on parked databases.
   * @returns ManagedPostgresAutovacuum The saved profile and its current application status.
   * @returns Problem Invalid profile, access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static setOrgManagedPostgresAutovacuum({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresAutovacuumRequest,
  }): CancelablePromise<ManagedPostgresAutovacuum | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/autovacuum',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read recent errors from native PostgreSQL pooled connections for the organization.
   * On the organization's database, returns newest first. The history keeps up to 1000 events per database for up to 24 hours. Reading history does not wake a parked database.
   * @returns ManagedPostgresErrorHistory Collection state and matching error metadata.
   * @returns Problem Invalid filter, permission, or database problem.
   * @throws ApiError
   */
  public static getOrgManagedPostgresErrorHistory({
    organization,
    id,
    sinceSeconds,
    sqlstate,
    limit = 40,
    from,
    until,
    binding,
  }: {
    /**
     * Organization that owns the database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Relative lookback in seconds (defaults to 3600). Use from and until for an exact window.
     */
    sinceSeconds?: number,
    /**
     * Filter by the five-character SQLSTATE reported by PostgreSQL.
     */
    sqlstate?: string,
    /**
     * Maximum number of matching pooled errors.
     */
    limit?: number,
    /**
     * Inclusive exact window start. Supply with until and omit since_seconds.
     */
    from?: string,
    /**
     * Exclusive exact window end, up to 24 hours after from.
     */
    until?: string,
    /**
     * Binding UUID or unattributed for events without a recorded binding. Requires from and until.
     */
    binding?: string,
  }): CancelablePromise<ManagedPostgresErrorHistory | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/errors',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'since_seconds': sinceSeconds,
        'sqlstate': sqlstate,
        'limit': limit,
        'from': from,
        'until': until,
        'binding': binding,
      },
    });
  }
  /**
   * Enable or disable collection of pooled PostgreSQL errors for the organization.
   * On the organization's database, collection defaults to disabled. Disabling collection keeps events already retained until they expire.
   * @returns ManagedPostgresErrorHistory The saved collection state and recent events.
   * @returns Problem Invalid settings, permission, or database problem.
   * @throws ApiError
   */
  public static setOrgManagedPostgresErrorHistory({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization that owns the database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresErrorHistoryRequest,
  }): CancelablePromise<ManagedPostgresErrorHistory | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/errors',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a bounded snapshot of an organization's public PostgreSQL schema.
   * Requires data:read (or admin), MFA, and organization permission to
   * bind the database. Returns the same fixed catalog rows and truncation
   * signal as the personal schema endpoint. Reading may wake the database.
   * Cache-Control no-store.
   *
   * @returns ManagedPostgresQueryResponse Bounded schema catalog rows (organization schema read).
   * @returns Problem Insufficient access, unavailable database, unsupported backend or rate limit (organization schema read).
   * @throws ApiError
   */
  public static getOrgManagedPostgresSchema({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresQueryResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/schema',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Rank statements by execution time over an observed window for the organization.
   * On the organization's database, reads stored numeric statement statistics for a single-zone native PostgreSQL database without waking it.
   * @returns ManagedPostgresQueryInsights Query statistics and observation coverage.
   * @returns Problem Invalid request, access denied, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresQueryInsights({
    organization,
    id,
    sinceSeconds,
    from,
    to,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Relative lookback in seconds. The server uses 3600 when the request has no window.
     */
    sinceSeconds?: number,
    /**
     * Start of a fixed window within the last 24 hours. Requires to and excludes since_seconds.
     */
    from?: string,
    /**
     * End of the fixed window. Requires from, and must fall between from and the current time.
     */
    to?: string,
  }): CancelablePromise<ManagedPostgresQueryInsights | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/query-insights',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'since_seconds': sinceSeconds,
        'from': from,
        'to': to,
      },
    });
  }
  /**
   * Set native PostgreSQL query statistics collection for the organization.
   * On the organization's database, applies the collection setting at an eligible primary restart. Historical observations remain available until they expire.
   * @returns ManagedPostgresQueryInsights Query statistics and observation coverage.
   * @returns Problem Invalid request, access denied, or unsupported backend.
   * @throws ApiError
   */
  public static setOrgManagedPostgresQueryInsights({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresQueryInsightsRequest,
  }): CancelablePromise<ManagedPostgresQueryInsights | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/query-insights',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Diagnose a native PostgreSQL primary for the organization.
   * On the organization's database, reads one bounded activity sample from the running primary. A parked database stays asleep and reports its state. Requires account-wide PostgreSQL read access.
   * @returns ManagedPostgresDiagnostics Primary activity or its current sample availability.
   * @returns Problem Access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresDiagnostics({
    organization,
    id,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresDiagnostics | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/diagnostics',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Inspect native PostgreSQL table health for the organization.
   * On the organization's database, reads a bounded sample of stored tables and leaf partitions from the running primary. Parked databases stay asleep.
   * @returns ManagedPostgresTableHealth Table health or its current sample availability.
   * @returns Problem Invalid options, access denied, database not found, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresTableHealth({
    organization,
    id,
    sort = 'size',
    limit = 20,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Sort the organization's table sample in descending order by total table and index size, estimated dead rows, or transaction ID age.
     */
    sort?: 'size' | 'dead-rows' | 'xid-age',
    /**
     * Maximum number of observed relations to return.
     */
    limit?: number,
  }): CancelablePromise<ManagedPostgresTableHealth | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/tables',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'sort': sort,
        'limit': limit,
      },
    });
  }
  /**
   * Queue a native PostgreSQL restore drill for the organization.
   * On the organization's database, saves an idempotent request for a temporary restore and may wake the source to write a verification marker.
   * @returns Problem Invalid request, access denied, busy, or unsupported backend.
   * @returns ManagedPostgresRestoreDrill The recorded drill. Reusing the same request ID returns its current outcome.
   * @throws ApiError
   */
  public static startOrgManagedPostgresRestoreDrill({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RequestManagedPostgresRestoreDrill,
  }): CancelablePromise<Problem | ManagedPostgresRestoreDrill> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drills',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL restore drill for the organization.
   * On the organization's database, reads a requested drill for the selected database. Reading the receipt leaves a parked source asleep.
   * @returns ManagedPostgresRestoreDrill The recorded drill and its progress.
   * @returns Problem Access denied, drill not found, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresRestoreDrill({
    organization,
    id,
    drillId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier returned when the database restore drill was queued.
     */
    drillId: string,
  }): CancelablePromise<ManagedPostgresRestoreDrill | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drills/{drill_id}',
      path: {
        'organization': organization,
        'id': id,
        'drill_id': drillId,
      },
    });
  }
  /**
   * Queue a native PostgreSQL upgrade rehearsal for the organization.
   * On the organization's database, queues a rehearsal of the target major on a private restore from verified archive evidence. The source keeps its current version and runtime state.
   * @returns Problem Invalid request, access denied, busy, or unsupported backend.
   * @returns ManagedPostgresUpgradeRehearsal The recorded rehearsal. Reuse the request ID with the same target major to read its current outcome.
   * @throws ApiError
   */
  public static startOrgManagedPostgresUpgradeRehearsal({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RequestManagedPostgresUpgradeRehearsal,
  }): CancelablePromise<Problem | ManagedPostgresUpgradeRehearsal> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/upgrade-rehearsals',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a native PostgreSQL upgrade rehearsal for the organization.
   * On the organization's database, reads the rehearsal progress or outcome for the selected source database.
   * @returns ManagedPostgresUpgradeRehearsal The recorded rehearsal and its progress.
   * @returns Problem Access denied, rehearsal not found, or unsupported backend.
   * @throws ApiError
   */
  public static getOrgManagedPostgresUpgradeRehearsal({
    organization,
    id,
    rehearsalId,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier returned when the upgrade rehearsal was queued.
     */
    rehearsalId: string,
  }): CancelablePromise<ManagedPostgresUpgradeRehearsal | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/upgrade-rehearsals/{rehearsal_id}',
      path: {
        'organization': organization,
        'id': id,
        'rehearsal_id': rehearsalId,
      },
    });
  }
  /**
   * Check native PostgreSQL archive evidence for a restore target for the organization.
   * On the organization's database, reads the selected base backup and bounded WAL evidence for this target. A covered result describes the archive at check time.
   * @returns ManagedPostgresRestoreCheck Archive evidence for the requested recovery point.
   * @returns Problem Invalid restore point, access denied, or unsupported backend.
   * @throws ApiError
   */
  public static checkOrgManagedPostgresRestore({
    organization,
    id,
    pointInTime,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * UTC timestamp to verify against the database's recoverable archive.
     */
    pointInTime: string,
  }): CancelablePromise<ManagedPostgresRestoreCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-check',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'point_in_time': pointInTime,
      },
    });
  }
  /**
   * Create a masked branch of a native PostgreSQL database for the organization.
   * On the organization's database, copies selected data into a fresh database using the supplied masking policy. The target remains in provisioning until the copy and its constraints are validated. Requires managed PostgreSQL manage scope, MFA, and verified email.
   * @returns Problem Request refused or service unavailable.
   * @returns ManagedPostgresDatabase Masked branch accepted for create a masked branch of a native PostgreSQL database for the organization.
   * @throws ApiError
   */
  public static createOrgManagedPostgresMaskedBranch({
    organization,
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: CreateManagedPostgresMaskedBranchRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresDatabase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/masked-branches',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Set the recovery region for a native PostgreSQL database for the organization.
   * @returns Problem Invalid region, insufficient access, or recovery unavailable.
   * @throws ApiError
   */
  public static setOrgManagedPostgresRecoveryRegion({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresRecoveryRegionRequest,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/recovery-region',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Restore the company database to a separate resource.
   * An owner or admin creates a restore within the source database's organization. The company plan, restore window and aggregate database reservation quota are enforced.
   * @returns Problem Problem while attempting to restore the company database to a separate resource.
   * @returns ManagedPostgresDatabase Result of the request to restore the company database to a separate resource.
   * @throws ApiError
   */
  public static restoreOrgManagedPostgresDatabase({
    organization,
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Organization selected to restore the company database to a separate resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RestoreManagedPostgresDatabaseRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Problem | ManagedPostgresDatabase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List restore drill attempts for an organization database
   * Lists retained drill attempts within the organization, newest recorded first. The read includes previous source data identities and requires managed PostgreSQL read permission.
   * @returns ManagedPostgresRestoreDrillList A page of drill evidence for the specified organization database
   * @returns Problem Organization authorization, cursor or database lookup error
   * @throws ApiError
   */
  public static listOrgManagedPostgresRestoreDrills({
    organization,
    id,
    limit = 20,
    cursor,
  }: {
    /**
     * Organization whose database and branch allowance are used for the drill.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Maximum number of restore drill attempts in one response.
     */
    limit?: number,
    /**
     * The next_cursor value from a previous page of this database's drill history.
     */
    cursor?: string,
  }): CancelablePromise<ManagedPostgresRestoreDrillList | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'limit': limit,
        'cursor': cursor,
      },
    });
  }
  /**
   * Start a PostgreSQL restore drill for an organization database
   * An authorized organization manager starts a SQL check on a temporary copy in the same organization. The caller's run ID and inputs identify retries.
   * @returns ManagedPostgresRestoreDrillRun Matching run already recorded for this organization database
   * @returns Problem Organization access, entitlement or drill admission failed
   * @throws ApiError
   */
  public static startOrgManagedPostgresRestoreDrillRun({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization whose database and branch allowance are used for the drill.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: StartManagedPostgresRestoreDrillRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillRun | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Check restore drill freshness for an organization database
   * Reports whether the latest recorded drill for the selected organization database meets the requested age limit. Organization members need managed PostgreSQL read permission.
   * @returns ManagedPostgresRestoreDrillCheck Organization database verdict evaluated against the requested age limit
   * @returns Problem Organization authorization, database selection or the supplied age limit was invalid
   * @throws ApiError
   */
  public static getOrgManagedPostgresRestoreDrillCheck({
    organization,
    id,
    maxAge,
    requireScheduledChecks,
  }: {
    /**
     * Organization whose database is assessed for recent restore evidence.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Positive age limit such as 24h or 7d. Each day is a fixed 24-hour interval.
     */
    maxAge: string,
    /**
     * Require passing row checks for the organization's current source and active schedule revision.
     */
    requireScheduledChecks?: boolean,
  }): CancelablePromise<ManagedPostgresRestoreDrillCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/check',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'max_age': maxAge,
        'require_scheduled_checks': requireScheduledChecks,
      },
    });
  }
  /**
   * Plan a restore drill for an organization database
   * Checks the selected organization database's restore bounds and its owner's current branch allowance without provisioning a copy. Organization members need managed PostgreSQL read permission.
   * @returns ManagedPostgresRestoreDrillPlan Organization database drill plan with its proposed restore point and capacity evidence
   * @returns Problem Organization authorization, database selection or plan input was invalid
   * @throws ApiError
   */
  public static planOrgManagedPostgresRestoreDrill({
    organization,
    id,
    pointInTime,
    expectTable,
    appRehearsal = false,
  }: {
    /**
     * Organization whose database and branch allowance are assessed.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Timestamp to validate against reported restore bounds. Omit to request a suggested point.
     */
    pointInTime?: string,
    /**
     * Optional unquoted schema.table name for the future SQL check.
     */
    expectTable?: string,
    /**
     * Preview a native app recovery rehearsal restore. Omit expect_table in this mode. When available history is unconfirmed, the plan can propose a point within the configured retention window.
     */
    appRehearsal?: boolean,
  }): CancelablePromise<ManagedPostgresRestoreDrillPlan | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/plan',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'point_in_time': pointInTime,
        'expect_table': expectTable,
        'app_rehearsal': appRehearsal,
      },
    });
  }
  /**
   * Read PostgreSQL recovery alerts (organization scope).
   * Returns the current policy and recent recovery alerts. Requires managed PostgreSQL read permission (organization restore drill runs alerts read).
   * @returns ManagedPostgresRecoveryAlerts Recovery alert policy and recorded history (organization restore drill runs alerts read).
   * @returns Problem Database access or policy validation failed (organization restore drill runs alerts read).
   * @throws ApiError
   */
  public static getOrgManagedPostgresRecoveryAlerts({
    organization,
    id,
  }: {
    /**
     * Organization owning the source database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresRecoveryAlerts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Enable or update PostgreSQL recovery alerts (organization scope).
   * Sets the alert policy for verified-owner email. Requires managed PostgreSQL manage permission and a verified email (organization restore drill runs alerts update).
   * @returns ManagedPostgresRecoveryAlerts Recovery alert policy and recorded history (organization restore drill runs alerts update).
   * @returns Problem Database access or policy validation failed (organization restore drill runs alerts update).
   * @throws ApiError
   */
  public static setOrgManagedPostgresRecoveryAlerts({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization owning the source database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ManagedPostgresRecoveryAlertPolicy,
  }): CancelablePromise<ManagedPostgresRecoveryAlerts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Disable PostgreSQL recovery alerts (organization scope).
   * Stops monitoring and records open alerts as resolved by disabling monitoring. Requires managed PostgreSQL manage permission and a verified email (organization restore drill runs alerts disable).
   * @returns ManagedPostgresRecoveryAlerts Recovery alert policy and recorded history (organization restore drill runs alerts disable).
   * @returns Problem Database access or policy validation failed (organization restore drill runs alerts disable).
   * @throws ApiError
   */
  public static disableOrgManagedPostgresRecoveryAlerts({
    organization,
    id,
  }: {
    /**
     * Organization owning the source database.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresRecoveryAlerts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Inspect recovery readiness for a organization database.
   * @returns ManagedPostgresRecoveryBrief The recovery verdict and recorded evidence for the requested organization database.
   * @throws ApiError
   */
  public static getOrgManagedPostgresRecoveryStatus({
    organization,
    id,
    maxAge,
  }: {
    /**
     * Slug of the organization that owns the native PostgreSQL resource.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Maximum age of passing drill evidence for the organization database, such as 24h or 7d. Defaults to 7d.
     */
    maxAge?: string,
  }): CancelablePromise<ManagedPostgresRecoveryBrief> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/recovery-status',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'max_age': maxAge,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the restore drill schedule for an organization database
   * Requires managed PostgreSQL read permission. Returns recorded scheduling and drill evidence without contacting the database. Supply every_seconds or clear_checks to preview a partial update (organization restore drill runs schedule read).
   * @returns ManagedPostgresRestoreDrillSchedule Schedule state and latest passing evidence (organization restore drill runs schedule read).
   * @returns Problem Database access, plan admission, lookup or validation failed (organization restore drill runs schedule read).
   * @throws ApiError
   */
  public static getOrgManagedPostgresRestoreDrillSchedule({
    organization,
    id,
    everySeconds,
    clearChecks,
  }: {
    /**
     * Organization owning the source database and its drill schedule.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Proposed interval in seconds for an organization database's cadence preview.
     */
    everySeconds?: number,
    /**
     * Preview removing saved checks from this organization database's schedule.
     */
    clearChecks?: boolean,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'organization': organization,
        'id': id,
      },
      query: {
        'every_seconds': everySeconds,
        'clear_checks': clearChecks,
      },
    });
  }
  /**
   * Enable or update the restore drill schedule for an organization database
   * Requires managed PostgreSQL manage permission and a regular credential that can authorize recurring branch usage. Repeating identical settings preserves the existing due time (organization restore drill runs schedule update).
   * @returns ManagedPostgresRestoreDrillSchedule Schedule state and latest passing evidence (organization restore drill runs schedule update).
   * @returns Problem Database access, plan admission, lookup or validation failed (organization restore drill runs schedule update).
   * @throws ApiError
   */
  public static setOrgManagedPostgresRestoreDrillSchedule({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization owning the source database and its drill schedule.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresRestoreDrillScheduleRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Apply a reviewed organization restore drill schedule update
   * Requires a regular organization credential with managed PostgreSQL manage permission. Submit the active schedule revision. Preserve saved checks by omitting check changes or provide reviewed replacements and their digest. Use clear_checks to remove the checks.
   * @returns ManagedPostgresRestoreDrillSchedule The organization database's active schedule after the reviewed update.
   * @returns Problem Organization access or validation prevented the reviewed schedule update.
   * @throws ApiError
   */
  public static updateOrgManagedPostgresRestoreDrillSchedule({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization owning the source database and its drill schedule.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: UpdateManagedPostgresRestoreDrillScheduleRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `The reviewed organization schedule is disabled or its configuration or revision has changed.`,
      },
    });
  }
  /**
   * Disable the restore drill schedule for an organization database
   * Requires managed PostgreSQL manage permission. No new drills are scheduled and any admitted run continues its normal lifecycle (organization restore drill runs schedule disable).
   * @returns ManagedPostgresRestoreDrillSchedule Schedule state and latest passing evidence (organization restore drill runs schedule disable).
   * @returns Problem Database access, plan admission, lookup or validation failed (organization restore drill runs schedule disable).
   * @throws ApiError
   */
  public static disableOrgManagedPostgresRestoreDrillSchedule({
    organization,
    id,
  }: {
    /**
     * Organization owning the source database and its drill schedule.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Preview replacement restore drill checks for an organization database
   * Compares replacement checks against the organization's active schedule without changing it. Requires managed PostgreSQL read permission and returns only the check names, reviewed revision and proposed replacement digest.
   * @returns ManagedPostgresRestoreDrillSchedule Current organization schedule with a preview that omits row-check values.
   * @returns Problem The organization database schedule or its proposed replacement inputs could not be read.
   * @throws ApiError
   */
  public static previewOrgManagedPostgresRestoreDrillScheduleUpdate({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization whose proposed restore drill check changes should be reviewed.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: PreviewManagedPostgresRestoreDrillScheduleUpdateRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillSchedule | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule/preview-update',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Run the active restore drill schedule for an organization database
   * Admits a private drill with the organization's active row checks and leaves the recurring slot in place. Requires a regular credential with managed PostgreSQL manage permission. Replay the same request ID to retrieve the admitted drill.
   * @returns ManagedPostgresRestoreDrillRun The existing organization drill for the submitted request ID.
   * @returns Problem The organization's run-now request was blocked by access, readiness, revision or capacity.
   * @throws ApiError
   */
  public static runOrgManagedPostgresRestoreDrillSchedule({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization whose restore drill schedule should run on demand.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: RunManagedPostgresRestoreDrillScheduleRequest,
  }): CancelablePromise<ManagedPostgresRestoreDrillRun | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule/run-now',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a PostgreSQL restore drill for an organization database
   * Organization members with managed PostgreSQL read permission can inspect the recorded restore, check and cleanup progress.
   * @returns ManagedPostgresRestoreDrillRun Recorded progress for the specified organization drill
   * @returns Problem Organization access or drill lookup failed
   * @throws ApiError
   */
  public static getOrgManagedPostgresRestoreDrillRun({
    organization,
    id,
    runId,
  }: {
    /**
     * Organization whose drill results are being read.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Identifier of the drill under the specified organization database.
     */
    runId: string,
  }): CancelablePromise<ManagedPostgresRestoreDrillRun | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/{run_id}',
      path: {
        'organization': organization,
        'id': id,
        'run_id': runId,
      },
    });
  }
  /**
   * Change the company database service class.
   * An owner or admin submits a durable resize request. The requested class must fit the company plan and provider capabilities; connection interruption may occur.
   * @returns Problem Problem while attempting to change the company database service class.
   * @returns ManagedPostgresResize Result of the request to change the company database service class.
   * @throws ApiError
   */
  public static resizeOrgManagedPostgresDatabase({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization selected to change the company database service class.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ResizeManagedPostgresDatabaseRequest,
  }): CancelablePromise<Problem | ManagedPostgresResize> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/resize',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Change the company database compute policy.
   * An owner or admin changes scale-to-zero policy with a durable request UUID. Current organization entitlements govern the request, including legacy databases.
   * @returns Problem Problem while attempting to change the company database compute policy.
   * @returns ManagedPostgresComputePolicyChange Result of the request to change the company database compute policy.
   * @throws ApiError
   */
  public static changeOrgManagedPostgresComputePolicy({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization selected to change the company database compute policy.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: ChangeManagedPostgresComputePolicyRequest,
  }): CancelablePromise<Problem | ManagedPostgresComputePolicyChange> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/compute-policy',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Set when a company scale-to-zero database suspends.
   * An owner or admin sets how long a scale-to-zero company database stays up after its last activity, from 60 to 3600 seconds, or with null returns it to the platform default. A running database takes the value the next time it suspends.
   * @returns ManagedPostgresSuspendTimeout The company database's suspend timeout in force.
   * @returns Problem Problem while setting when the company database suspends.
   * @throws ApiError
   */
  public static setOrgManagedPostgresSuspendTimeout({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization selected to set when a company database suspends.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresSuspendTimeoutRequest,
  }): CancelablePromise<ManagedPostgresSuspendTimeout | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/databases/{id}/suspend-timeout',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Rotate a credential for a company app binding.
   * An owner or admin starts the existing credential refresh protocol. The previous generation stays valid until runtime delivery completes; the binding ID is preserved.
   * @returns ManagedPostgresBinding Result of the request to rotate a credential for a company app binding.
   * @returns Problem Problem while attempting to rotate a credential for a company app binding.
   * @throws ApiError
   */
  public static rotateOrgManagedPostgresBinding({
    organization,
    id,
    idempotencyKey,
  }: {
    /**
     * Organization selected to rotate a credential for a company app binding.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedPostgresBinding | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/postgres/bindings/{id}/rotate',
      path: {
        'organization': organization,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Get timeout defaults for a native pooled app binding for the organization.
   * @returns ManagedPostgresBindingTimeouts Saved values and the pool refresh state.
   * @returns Problem Problem reading binding timeout defaults.
   * @throws ApiError
   */
  public static getOrgManagedPostgresBindingTimeouts({
    organization,
    id,
  }: {
    /**
     * Organization that owns the app binding.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
  }): CancelablePromise<ManagedPostgresBindingTimeouts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/bindings/{id}/timeouts',
      path: {
        'organization': organization,
        'id': id,
      },
    });
  }
  /**
   * Save timeout defaults for a native pooled app binding for the organization.
   * On the organization's database, changes the supplied settings on a ready read_write or read_only binding. Zero disables a setting. Application happens asynchronously and existing transactions keep their current defaults.
   * @returns ManagedPostgresBindingTimeouts Saved values and the pool refresh state.
   * @returns Problem Invalid settings, conflict, or provider problem.
   * @throws ApiError
   */
  public static setOrgManagedPostgresBindingTimeouts({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Organization that owns the app binding.
     */
    organization: string,
    /**
     * Opaque Gregale managed PostgreSQL resource identifier.
     */
    id: string,
    requestBody: SetManagedPostgresBindingTimeoutsRequest,
  }): CancelablePromise<ManagedPostgresBindingTimeouts | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/postgres/bindings/{id}/timeouts',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read the organization's PostgreSQL usage totals.
   * Aggregates normalized usage across company database namespaces after billing adoption. Billing seats may read these totals without receiving database names or credentials.
   * @returns ManagedPostgresUsageResponse Result of the request to read the organization's PostgreSQL usage totals.
   * @returns Problem Problem while attempting to read the organization's PostgreSQL usage totals.
   * @throws ApiError
   */
  public static getOrgManagedPostgresUsage({
    organization,
  }: {
    /**
     * Organization selected to read the organization's postgresql usage totals.
     */
    organization: string,
  }): CancelablePromise<ManagedPostgresUsageResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/postgres/usage',
      path: {
        'organization': organization,
      },
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
}
