/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsDashboard } from '../models/AnalyticsDashboard.js';
import type { AnalyticsDashboardCreateRequest } from '../models/AnalyticsDashboardCreateRequest.js';
import type { AnalyticsDashboardList } from '../models/AnalyticsDashboardList.js';
import type { AnalyticsDashboardUpdateRequest } from '../models/AnalyticsDashboardUpdateRequest.js';
import type { AnalyticsExportDestination } from '../models/AnalyticsExportDestination.js';
import type { AnalyticsExportDestinationList } from '../models/AnalyticsExportDestinationList.js';
import type { AnalyticsIngestKey } from '../models/AnalyticsIngestKey.js';
import type { AnalyticsIngestKeyList } from '../models/AnalyticsIngestKeyList.js';
import type { AnalyticsReleaseReview } from '../models/AnalyticsReleaseReview.js';
import type { AnalyticsReleaseReviewList } from '../models/AnalyticsReleaseReviewList.js';
import type { AnalyticsReleaseReviewRequest } from '../models/AnalyticsReleaseReviewRequest.js';
import type { AnalyticsSettings } from '../models/AnalyticsSettings.js';
import type { CreateAnalyticsExportDestinationRequest } from '../models/CreateAnalyticsExportDestinationRequest.js';
import type { CreateAnalyticsIngestKeyRequest } from '../models/CreateAnalyticsIngestKeyRequest.js';
import type { CreateReleaseRecoveryRequest } from '../models/CreateReleaseRecoveryRequest.js';
import type { CreateReleaseRecoveryValidationCohortRequest } from '../models/CreateReleaseRecoveryValidationCohortRequest.js';
import type { CreateReleaseRecoveryValidationRequest } from '../models/CreateReleaseRecoveryValidationRequest.js';
import type { DeploymentTrafficChangeList } from '../models/DeploymentTrafficChangeList.js';
import type { FeatureFlagKillResponse } from '../models/FeatureFlagKillResponse.js';
import type { FeatureFlagVersion } from '../models/FeatureFlagVersion.js';
import type { FlagDecision } from '../models/FlagDecision.js';
import type { FlagEventsRequest } from '../models/FlagEventsRequest.js';
import type { FlagEventsResponse } from '../models/FlagEventsResponse.js';
import type { FlagEvidencePage } from '../models/FlagEvidencePage.js';
import type { FlagExperiment } from '../models/FlagExperiment.js';
import type { FlagExperimentCreateRequest } from '../models/FlagExperimentCreateRequest.js';
import type { FlagExperimentHoldout } from '../models/FlagExperimentHoldout.js';
import type { FlagExperimentHoldoutReport } from '../models/FlagExperimentHoldoutReport.js';
import type { FlagExperimentLayerList } from '../models/FlagExperimentLayerList.js';
import type { FlagExperimentLayerRequest } from '../models/FlagExperimentLayerRequest.js';
import type { FlagExperimentList } from '../models/FlagExperimentList.js';
import type { FlagExperimentResults } from '../models/FlagExperimentResults.js';
import type { FlagExperimentShipRequest } from '../models/FlagExperimentShipRequest.js';
import type { FlagExperimentShipResponse } from '../models/FlagExperimentShipResponse.js';
import type { FlagLifecycleReport } from '../models/FlagLifecycleReport.js';
import type { FlagNotificationSettings } from '../models/FlagNotificationSettings.js';
import type { FlagNotificationSettingsRequest } from '../models/FlagNotificationSettingsRequest.js';
import type { FlagOutcomesResponse } from '../models/FlagOutcomesResponse.js';
import type { FlagRolloutPromotion } from '../models/FlagRolloutPromotion.js';
import type { FlagRolloutPromotionRequest } from '../models/FlagRolloutPromotionRequest.js';
import type { FlagsBundle } from '../models/FlagsBundle.js';
import type { FunnelAlertHistoryPage } from '../models/FunnelAlertHistoryPage.js';
import type { FunnelAlertSnapshot } from '../models/FunnelAlertSnapshot.js';
import type { FunnelDeploymentComparisonPreview } from '../models/FunnelDeploymentComparisonPreview.js';
import type { FunnelReleaseComparisonPending } from '../models/FunnelReleaseComparisonPending.js';
import type { FunnelReleaseComparisonPreview } from '../models/FunnelReleaseComparisonPreview.js';
import type { FunnelReleaseMonitorResponse } from '../models/FunnelReleaseMonitorResponse.js';
import type { FunnelReleaseMonitorSettings } from '../models/FunnelReleaseMonitorSettings.js';
import type { IngestEventsRequest } from '../models/IngestEventsRequest.js';
import type { InsightAccountActivityPage } from '../models/InsightAccountActivityPage.js';
import type { InsightCohort } from '../models/InsightCohort.js';
import type { InsightCohortList } from '../models/InsightCohortList.js';
import type { InsightCohortRequest } from '../models/InsightCohortRequest.js';
import type { InsightCohortUpdate } from '../models/InsightCohortUpdate.js';
import type { InsightEventAccountsPage } from '../models/InsightEventAccountsPage.js';
import type { InsightEventAccountsRequest } from '../models/InsightEventAccountsRequest.js';
import type { InsightEventNamesRegistered } from '../models/InsightEventNamesRegistered.js';
import type { InsightEventPathAccountsPage } from '../models/InsightEventPathAccountsPage.js';
import type { InsightEventPathAccountsRequest } from '../models/InsightEventPathAccountsRequest.js';
import type { InsightEventPaths } from '../models/InsightEventPaths.js';
import type { InsightEventPathsRequest } from '../models/InsightEventPathsRequest.js';
import type { InsightEventSeries } from '../models/InsightEventSeries.js';
import type { InsightFunnel } from '../models/InsightFunnel.js';
import type { InsightFunnelAccountsPage } from '../models/InsightFunnelAccountsPage.js';
import type { InsightFunnelAccountsRequest } from '../models/InsightFunnelAccountsRequest.js';
import type { InsightFunnelDropOffRequest } from '../models/InsightFunnelDropOffRequest.js';
import type { InsightFunnelDropOffResult } from '../models/InsightFunnelDropOffResult.js';
import type { InsightFunnelPeriodComparison } from '../models/InsightFunnelPeriodComparison.js';
import type { InsightFunnelPeriodRequest } from '../models/InsightFunnelPeriodRequest.js';
import type { InsightFunnelRequest } from '../models/InsightFunnelRequest.js';
import type { InsightImport } from '../models/InsightImport.js';
import type { InsightImportBatchRequest } from '../models/InsightImportBatchRequest.js';
import type { InsightImportBatchResult } from '../models/InsightImportBatchResult.js';
import type { InsightImportDeletion } from '../models/InsightImportDeletion.js';
import type { InsightImportList } from '../models/InsightImportList.js';
import type { InsightRequests } from '../models/InsightRequests.js';
import type { InsightRetention } from '../models/InsightRetention.js';
import type { InsightRetentionAccountsPage } from '../models/InsightRetentionAccountsPage.js';
import type { InsightRetentionAccountsRequest } from '../models/InsightRetentionAccountsRequest.js';
import type { InsightRetentionComparison } from '../models/InsightRetentionComparison.js';
import type { InsightRetentionComparisonRequest } from '../models/InsightRetentionComparisonRequest.js';
import type { InsightRetentionRequest } from '../models/InsightRetentionRequest.js';
import type { InsightSavedAccountCohort } from '../models/InsightSavedAccountCohort.js';
import type { InsightSavedAccountCohortList } from '../models/InsightSavedAccountCohortList.js';
import type { InsightSavedAccountCohortRequest } from '../models/InsightSavedAccountCohortRequest.js';
import type { InsightTrendComparison } from '../models/InsightTrendComparison.js';
import type { InsightTrendComparisonRequest } from '../models/InsightTrendComparisonRequest.js';
import type { InsightTrendEventPairRequest } from '../models/InsightTrendEventPairRequest.js';
import type { InsightTrendPeriodComparison } from '../models/InsightTrendPeriodComparison.js';
import type { InsightTrendPeriodRequest } from '../models/InsightTrendPeriodRequest.js';
import type { InsightTrendReleaseComparison } from '../models/InsightTrendReleaseComparison.js';
import type { InsightTrendReleaseRequest } from '../models/InsightTrendReleaseRequest.js';
import type { InspectFeatureFlagRequest } from '../models/InspectFeatureFlagRequest.js';
import type { RegisterInsightEventNamesRequest } from '../models/RegisterInsightEventNamesRequest.js';
import type { ReleaseFunnelDropOffAccountsRequest } from '../models/ReleaseFunnelDropOffAccountsRequest.js';
import type { ReleaseFunnelDropOffComparison } from '../models/ReleaseFunnelDropOffComparison.js';
import type { ReleaseFunnelDropOffRequest } from '../models/ReleaseFunnelDropOffRequest.js';
import type { ReleaseRecovery } from '../models/ReleaseRecovery.js';
import type { ReleaseRecoveryAccountsPage } from '../models/ReleaseRecoveryAccountsPage.js';
import type { ReleaseRecoveryDetail } from '../models/ReleaseRecoveryDetail.js';
import type { ReleaseRecoveryList } from '../models/ReleaseRecoveryList.js';
import type { ReleaseRecoveryRetentionSnapshot } from '../models/ReleaseRecoveryRetentionSnapshot.js';
import type { ReleaseRecoveryValidation } from '../models/ReleaseRecoveryValidation.js';
import type { ReleaseRecoveryValidationRetention } from '../models/ReleaseRecoveryValidationRetention.js';
import type { ReleaseRetentionCapture } from '../models/ReleaseRetentionCapture.js';
import type { ReleaseRetentionTarget } from '../models/ReleaseRetentionTarget.js';
import type { RetentionAlertAccountsPage } from '../models/RetentionAlertAccountsPage.js';
import type { RetentionAlertSnapshot } from '../models/RetentionAlertSnapshot.js';
import type { RetentionFollowUpProgress } from '../models/RetentionFollowUpProgress.js';
import type { RetentionReleaseAccountsRequest } from '../models/RetentionReleaseAccountsRequest.js';
import type { RollbackFeatureFlagsRequest } from '../models/RollbackFeatureFlagsRequest.js';
import type { SavedFunnelReleaseComparisonPreview } from '../models/SavedFunnelReleaseComparisonPreview.js';
import type { SavedInsight } from '../models/SavedInsight.js';
import type { SavedInsightChannel } from '../models/SavedInsightChannel.js';
import type { SavedInsightList } from '../models/SavedInsightList.js';
import type { SavedInsightRequest } from '../models/SavedInsightRequest.js';
import type { SavedInsightResult } from '../models/SavedInsightResult.js';
import type { SaveFunnelReleaseComparisonRequest } from '../models/SaveFunnelReleaseComparisonRequest.js';
import type { SaveReleaseRecoveryRetentionSnapshotRequest } from '../models/SaveReleaseRecoveryRetentionSnapshotRequest.js';
import type { SaveRetentionFollowUpRequest } from '../models/SaveRetentionFollowUpRequest.js';
import type { SetReleaseRecoveryFixRequest } from '../models/SetReleaseRecoveryFixRequest.js';
import type { StartInsightImportRequest } from '../models/StartInsightImportRequest.js';
import type { UpdateAnalyticsSettingsRequest } from '../models/UpdateAnalyticsSettingsRequest.js';
import type { UpdateFeatureFlagsRequest } from '../models/UpdateFeatureFlagsRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class FlagsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read current or historical feature flag configuration.
   * Requires operator enablement via FAAS_FLAGS_ENABLED. Account-scoped read credentials only; app deploy tokens cannot read project-wide targeting lists.
   * @returns FeatureFlagVersion Current or selected historical configuration publication.
   * @throws ApiError
   */
  public static getProjectFlags({
    slug,
    environment,
    version,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Historical version; omit for current.
     */
    version?: number,
  }): CancelablePromise<FeatureFlagVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/flags',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'version': version,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Publish an atomic feature flag configuration.
   * Requires deploy-write scope and MFA when configured. expected_version zero creates the first version; conflicting writes return 409. Customers must belong to the account. Allocation seeds are immutable.
   * @returns FeatureFlagVersion Newly committed configuration with its assigned version.
   * @throws ApiError
   */
  public static publishProjectFlags({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: UpdateFeatureFlagsRequest,
  }): CancelablePromise<FeatureFlagVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/flags',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * List up to 100 immutable configuration versions.
   * Returns publication audit metadata in descending order; use before_version to continue history.
   * @returns FeatureFlagVersion Configuration history in descending version order.
   * @throws ApiError
   */
  public static listProjectFlagVersions({
    slug,
    environment,
    beforeVersion,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Exclusive version boundary for older history pages.
     */
    beforeVersion?: number,
  }): CancelablePromise<Array<FeatureFlagVersion>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/flags/versions',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'before_version': beforeVersion,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Report each flag's owner, expiry, last change and use.
   * Flags whose attention list is not empty need a decision: expired, expires_soon (within 7 days), stale (serves one value and unchanged for 14 days), never_evaluated (enabled, no decision in 7 days of retained request telemetry) or no_owner. An hourly check also records one flags.lifecycle_attention audit event per flag, reason and configuration version.
   * @returns FlagLifecycleReport Lifecycle report for the current configuration.
   * @throws ApiError
   */
  public static getProjectFlagLifecycle({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FlagLifecycleReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/flags/lifecycle',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Read the channels an environment's flag notifications go to.
   * Experiment decisions (ship a variant, keep control) and problems (guardrail rollback, sample ratio mismatch) of experiments without their own channels, a weekly digest of flags that need a decision and flag expiries go to these notification channels. Needs the flag_notifications release.
   * @returns FlagNotificationSettings The environment's flag notification channels; empty when off.
   * @throws ApiError
   */
  public static getProjectFlagNotifications({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FlagNotificationSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/flags/notifications',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Replace the channels an environment's flag notifications go to.
   * Up to 5 of the account's notification channels; an empty list turns the environment's flag notifications off. Queued notifications keep the channels they were queued with.
   * @returns FlagNotificationSettings The environment's new flag notification channels.
   * @throws ApiError
   */
  public static setProjectFlagNotifications({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: FlagNotificationSettingsRequest,
  }): CancelablePromise<FlagNotificationSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/flags/notifications',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Publish a previous flag configuration as a new version.
   * Requires the current expected_version and preserves allocation seeds; history remains immutable.
   * @returns FeatureFlagVersion New publication restored from the requested historical configuration.
   * @throws ApiError
   */
  public static rollbackProjectFlags({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: RollbackFeatureFlagsRequest,
  }): CancelablePromise<FeatureFlagVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/flags/rollback',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Explain a current or historical customer decision without exposure.
   * Simulates ordered customer rules against the selected immutable configuration; this call records no application exposure.
   * @returns FlagDecision Evaluation explanation for the supplied customer context.
   * @throws ApiError
   */
  public static inspectProjectFlag({
    slug,
    environment,
    key,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Application flag key to evaluate or filter retained evidence.
     */
    key: string,
    requestBody: InspectFeatureFlagRequest,
  }): CancelablePromise<FlagDecision> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/flags/{key}/inspect',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Inspect retained requests with application-reported flag evidence.
   * Debugger entitlement and retention apply. Counts weight collapsed telemetry rows; rows with different decisions remain separate. These are operational observations, not exactly-once exposure counts or causal experiment results.
   * @returns FlagEvidencePage Retained request cohort page with stable pagination window.
   * @throws ApiError
   */
  public static listProjectFlagRequests({
    slug,
    environment,
    key,
    customerId,
    value,
    variant,
    used,
    since = '24h',
    cursor,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Application flag key to evaluate or filter retained evidence.
     */
    key: string,
    /**
     * Verified platform tenant UUID.
     */
    customerId?: string,
    /**
     * Filter the evaluated boolean.
     */
    value?: boolean,
    /**
     * Filter the selected named variant; mutually exclusive with value.
     */
    variant?: string,
    /**
     * Filter application-reported exposure.
     */
    used?: boolean,
    /**
     * Lookback clamped to plan retention.
     */
    since?: string,
    /**
     * Cursor from the preceding page; preserve filters.
     */
    cursor?: string,
  }): CancelablePromise<FlagEvidencePage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/flags/{key}/requests',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'customer_id': customerId,
        'value': value,
        'variant': variant,
        'used': used,
        'since': since,
        'cursor': cursor,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Compare retained request outcomes by evaluated flag value.
   * Debugger entitlement and retention apply. Counts weight collapsed telemetry rows; used is application-reported. Optional rule and configuration-version filters isolate a targeting decision. HTTP 5xx rates and request-weighted latency percentiles are operational observations, not causal experiment results. Latencies use conservative bucket upper bounds.
   * @returns FlagOutcomesResponse Bounded retained request outcomes grouped by decision type and value.
   * @throws ApiError
   */
  public static getProjectFlagOutcomes({
    slug,
    environment,
    key,
    customerId,
    ruleId,
    configVersion,
    since = '24h',
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Application flag key to evaluate or filter retained evidence.
     */
    key: string,
    /**
     * Restrict the rollup to one gateway-attributed customer UUID.
     */
    customerId?: string,
    /**
     * Restrict the rollup to decisions matched by one targeting rule.
     */
    ruleId?: string,
    /**
     * Restrict the rollup to one immutable flag configuration version.
     */
    configVersion?: number,
    /**
     * Aggregation duration capped by the account's debugger retention.
     */
    since?: string,
  }): CancelablePromise<FlagOutcomesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/flags/{key}/outcomes',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'customer_id': customerId,
        'rule_id': ruleId,
        'config_version': configVersion,
        'since': since,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Promote one progressive flag rollout stage when its health gates pass.
   * Requires deploy-write scope and MFA. Evidence is isolated to the target rule and its configured window. A held result is a successful evaluation with no configuration change; latency is the conservative upper bound of retained telemetry buckets.
   * @returns FlagRolloutPromotion Stage promotion, health hold, or completed rollout with evidence summary.
   * @throws ApiError
   */
  public static promoteProjectFlagRollout({
    slug,
    environment,
    key,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Application flag key to evaluate or filter retained evidence.
     */
    key: string,
    requestBody: FlagRolloutPromotionRequest,
  }): CancelablePromise<FlagRolloutPromotion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/flags/{key}/rollout/promote',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
      },
    });
  }
  /**
   * Kill one flag on the latest configuration.
   * Requires deploy-write scope and MFA. Sets the flag's kill on the latest published configuration, so every evaluation serves the application's fallback. Takes no expected version, re-reads the configuration when another publish wins the race, and is idempotent; changed is false when the flag was already killed. Unlike other flag writes, an agent connection needs no person's approval for it. Revive a flag by publishing the configuration.
   * @returns FeatureFlagKillResponse The flag is killed.
   * @throws ApiError
   */
  public static killProjectFlag({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Application flag key to evaluate or filter retained evidence.
     */
    key: string,
  }): CancelablePromise<FeatureFlagKillResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/flags/{key}/kill',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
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
      },
    });
  }
  /**
   * Read the live workload’s project-environment flag bundle.
   * Requires an RS256 workload identity token with audience gregale:flags from an active app instance. Project and environment are derived from the deployment; query parameters cannot select another scope. Clients advertise runtime evaluation capabilities; a bundle using a capability is withheld from older clients that do not advertise it.
   * @returns FlagsBundle Runtime configuration for the authenticated workload environment.
   * @throws ApiError
   */
  public static getRuntimeFlags({
    xFaasFlagsCapabilities,
  }: {
    /**
     * Comma-separated optional runtime SDK capabilities. Subject-aware SDKs advertise subject-targeting-v1.
     */
    xFaasFlagsCapabilities?: string,
  }): CancelablePromise<FlagsBundle> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/runtime/flags',
      headers: {
        'X-Faas-Flags-Capabilities': xFaasFlagsCapabilities,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        426: `Runtime SDK does not support a capability used by the current flag bundle.`,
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
   * List an environment's flag experiments.
   * Experiments compare the variants of a variant flag's weighted rule by the share of exposed customers that later send a conversion event.
   * @returns FlagExperimentList The environment's experiments, newest first.
   * @throws ApiError
   */
  public static listProjectFlagExperiments({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FlagExperimentList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/experiments',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Create, and optionally start, a flag experiment.
   * The rule must be a weighted rule of an enabled variant flag that allocates by customer; control must be one of its variants. One experiment runs per rule; FlagExperimentsMaxRunning run per environment.
   * @returns FlagExperiment The created experiment, running when start was set.
   * @throws ApiError
   */
  public static createProjectFlagExperiment({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: FlagExperimentCreateRequest,
  }): CancelablePromise<FlagExperiment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/experiments',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Another experiment uses the key or already runs on the rule, or the environment is at its experiment limit.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read one flag experiment.
   * @returns FlagExperiment The experiment.
   * @throws ApiError
   */
  public static getProjectFlagExperiment({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Experiment key, unique within the environment.
     */
    key: string,
  }): CancelablePromise<FlagExperiment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/experiments/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
      },
    });
  }
  /**
   * Delete a flag experiment that is not running, with its units.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectFlagExperiment({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Experiment key, unique within the environment.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/experiments/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The experiment is running; stop it first.`,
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
   * Start a draft flag experiment.
   * @returns FlagExperiment The running experiment.
   * @throws ApiError
   */
  public static startProjectFlagExperiment({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Experiment key, unique within the environment.
     */
    key: string,
  }): CancelablePromise<FlagExperiment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/experiments/{key}/start',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Another experiment already runs on the rule, or the environment is at its running limit.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Stop a running flag experiment and freeze its results.
   * @returns FlagExperiment The stopped experiment.
   * @throws ApiError
   */
  public static stopProjectFlagExperiment({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Experiment key, unique within the environment.
     */
    key: string,
  }): CancelablePromise<FlagExperiment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/experiments/{key}/stop',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
      },
    });
  }
  /**
   * Serve one variant to every customer of an experiment's rule.
   * Publishes the flag configuration with the experiment's rule serving the variant, and stops the experiment if it is still running. The previous configuration version can be restored.
   * @returns FlagExperimentShipResponse The experiment and the published configuration version.
   * @throws ApiError
   */
  public static shipProjectFlagExperiment({
    slug,
    environment,
    key,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Experiment key, unique within the environment.
     */
    key: string,
    requestBody: FlagExperimentShipRequest,
  }): CancelablePromise<FlagExperimentShipResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/experiments/{key}/ship',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read a flag experiment's sequential results.
   * Each variant is compared with control by an always-valid mixture sequential probability ratio test, so results may be read at any time. A sample ratio mismatch against the rule's weights is reported first. Ratio metrics use the delta method; percentile metrics a fixed-horizon bootstrap; bandits report each arm's best-arm probability and expected loss instead of p-values.
   * @returns FlagExperimentResults Per-variant conversion, lift, confidence sequence and status.
   * @throws ApiError
   */
  public static getProjectFlagExperimentResults({
    slug,
    environment,
    key,
    segment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Experiment key, unique within the environment.
     */
    key: string,
    /**
     * Cohort key: split a binary customer experiment's results by the cohort's members.
     */
    segment?: string,
  }): CancelablePromise<FlagExperimentResults> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/experiments/{key}/results',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'segment': segment,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the environment's experiment layers.
   * Each layer with the slices its running experiments hold and the basis points still free.
   * @returns FlagExperimentLayerList The environment's layers.
   * @throws ApiError
   */
  public static listProjectFlagExperimentLayers({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FlagExperimentLayerList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/experiment-layers',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Create an experiment layer.
   * Publishes a flag configuration with the new layer and a random seed. At most 10 layers per environment (409 flag_experiment_layer_limit).
   * @returns FlagExperimentLayerList The environment's layers with the new one.
   * @throws ApiError
   */
  public static createProjectFlagExperimentLayer({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: FlagExperimentLayerRequest,
  }): CancelablePromise<FlagExperimentLayerList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/experiment-layers',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Delete an experiment layer.
   * Refused with 409 flag_experiment_running while a running experiment holds a slice of it.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectFlagExperimentLayer({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the layer to delete.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/experiment-layers/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
      },
    });
  }
  /**
   * Read the environment holdout.
   * The basis points of customers that see every running experiment's control.
   * @returns FlagExperimentHoldout The holdout.
   * @throws ApiError
   */
  public static getProjectFlagExperimentHoldout({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FlagExperimentHoldout> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/experiment-holdout',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Set the environment holdout.
   * 0 to 2000 basis points; 0 turns it off. Refused with 409 flag_experiment_running while an experiment runs, so no experiment's population changes under it.
   * @returns FlagExperimentHoldout The holdout as set.
   * @throws ApiError
   */
  public static setProjectFlagExperimentHoldout({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: FlagExperimentHoldout,
  }): CancelablePromise<FlagExperimentHoldout> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/experiment-holdout',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare held-out customers with everyone else.
   * The cumulative effect of experimentation: the share of held-out and other active customers that sent the event in the range (default the last 30 days). Requires product analytics.
   * @returns FlagExperimentHoldoutReport The holdout report.
   * @throws ApiError
   */
  public static getProjectFlagExperimentHoldoutReport({
    slug,
    environment,
    event,
    from,
    until,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * The event whose senders count as converted.
     */
    event: string,
    /**
     * Report start (RFC 3339); defaults to 30 days ago.
     */
    from?: string,
    /**
     * Report end (RFC 3339); defaults to the request time.
     */
    until?: string,
  }): CancelablePromise<FlagExperimentHoldoutReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/experiment-holdout/report',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'event': event,
        'from': from,
        'until': until,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read a product analytics event series.
   * Counts, distinct units and summed value of one track() event per time bucket, optionally filtered by properties and broken down by a flag's served value or a property. Requires the product_analytics platform flag and a plan with analytics retention. The range defaults to the last 7 days and is bounded by the plan's analytics retention and AnalyticsQueryMaxDays.
   * @returns InsightEventSeries The event series.
   * @throws ApiError
   */
  public static getProjectInsightEvents({
    slug,
    environment,
    event,
    interval = 'day',
    align,
    unit = 'customer',
    includeProperties,
    property,
    propertyValue,
    by,
    where,
    from,
    until,
    cohort,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Event name.
     */
    event: string,
    /**
     * Week starts on Monday in UTC and requires raw event history.
     */
    interval?: 'hour' | 'day' | 'week',
    /**
     * Align day and hour buckets to UTC calendar boundaries.
     */
    align?: 'calendar',
    /**
     * What Units counts.
     */
    unit?: 'customer' | 'subject',
    /**
     * Include property names observed in the raw event range.
     */
    includeProperties?: boolean,
    /**
     * Include independently counted series for up to twenty literal values, prioritizing property_value selections and then frequency for this key. Requires raw event history and cannot be combined with by.
     */
    property?: string,
    /**
     * Literal values to include even when less frequent. Requires property.
     */
    propertyValue?: Array<string>,
    /**
     * Breakdown: flag:KEY or property:KEY, or with unit subject profile:KEY.
     */
    by?: string,
    /**
     * Repeatable KEY:VALUE property filter. With unit subject, profile.KEY:VALUE keeps users whose profile holds the value.
     */
    where?: Array<string>,
    /**
     * Range start (RFC 3339).
     */
    from?: string,
    /**
     * Range end (RFC 3339); defaults to now.
     */
    until?: string,
    /**
     * Key of a live cohort in this environment. Only account units are supported. The series uses its latest successful materialization.
     */
    cohort?: string,
  }): CancelablePromise<InsightEventSeries> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/events',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'event': event,
        'interval': interval,
        'align': align,
        'unit': unit,
        'include_properties': includeProperties,
        'property': property,
        'property_value': propertyValue,
        'by': by,
        'where': where,
        'from': from,
        'until': until,
        'cohort': cohort,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compute a product analytics funnel.
   * Read-only. Units that did the steps in order, each step after the previous one, within the window from the first step. A flag breakdown uses the flag value carried by the unit's first-step event. Live cohort funnels use the same range for both cohorts and count completions before the range end.
   * @returns InsightFunnel Units and conversion per step, overall and per breakdown value.
   * @throws ApiError
   */
  public static postProjectInsightFunnel({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelRequest,
  }): CancelablePromise<InsightFunnel> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compute product analytics retention.
   * Read-only. Cohorts units by the period of their first start event and reports which sent the return event in each following period; only ended periods count. The range defaults to the last 28 days. Two live cohorts use a single range and cutoff.
   * @returns InsightRetention Overall, per-cohort and per-breakdown retention.
   * @throws ApiError
   */
  public static postProjectInsightRetention({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightRetentionRequest,
  }): CancelablePromise<InsightRetention> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/retention',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read request telemetry by flag value.
   * Requests, server errors and p95 latency per served value of one flag, from request telemetry and within its retention. The range defaults to the last day.
   * @returns InsightRequests Request telemetry per flag value.
   * @throws ApiError
   */
  public static getProjectInsightRequests({
    slug,
    environment,
    flag,
    from,
    until,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Flag key.
     */
    flag: string,
    /**
     * Start of the request telemetry range (RFC 3339); defaults to one day ago.
     */
    from?: string,
    /**
     * End of the request telemetry range (RFC 3339); defaults to now.
     */
    until?: string,
  }): CancelablePromise<InsightRequests> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/requests',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'flag': flag,
        'from': from,
        'until': until,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the environment's saved insights.
   * Saved insights with their query, schedule, last scheduled value and alert state. Anyone who can read the project lists them. Requires the saved_insights and product_analytics platform flags.
   * @returns SavedInsightList The environment's saved insights.
   * @throws ApiError
   */
  public static listProjectSavedInsights({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<SavedInsightList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Save an insight.
   * Saves an events, funnel or retention query over the last range_days days, with an optional daily or weekly digest and threshold alert sent to the account's notification channels. At most 50 per environment (409 saved_insight_limit).
   * @returns SavedInsight The created saved insight.
   * @throws ApiError
   */
  public static createProjectSavedInsight({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: SavedInsightRequest,
  }): CancelablePromise<SavedInsight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read one saved insight.
   * A saved insight's query, schedule, last scheduled value, alert state and last error.
   * @returns SavedInsight The saved insight.
   * @throws ApiError
   */
  public static getProjectSavedInsight({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved insight key.
     */
    key: string,
  }): CancelablePromise<SavedInsight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
   * Replace a saved insight.
   * Replaces the query and schedule. Changing the query, range or alert resets the alert state to ok.
   * @returns SavedInsight The replaced saved insight.
   * @throws ApiError
   */
  public static replaceProjectSavedInsight({
    slug,
    environment,
    key,
    requestBody,
    expectedUpdatedAt,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the saved insight to replace.
     */
    key: string,
    requestBody: SavedInsightRequest,
    /**
     * Only replace the report if its updated_at still matches.
     */
    expectedUpdatedAt?: string,
  }): CancelablePromise<SavedInsight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'expected_updated_at': expectedUpdatedAt,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Delete a saved insight.
   * Its digests and alert stop.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectSavedInsight({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the saved insight to delete.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
   * Run a saved insight now.
   * Read-only. Runs the saved query over its last range_days days, clamped to the plan's analytics retention, and returns its value and result. format=csv returns a CSV attachment instead: one row per series point, funnel step or retention period.
   * @returns SavedInsightResult The saved insight's value and result.
   * @throws ApiError
   */
  public static runProjectSavedInsight({
    slug,
    environment,
    key,
    format,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the saved insight to run.
     */
    key: string,
    /**
     * json (default) or csv.
     */
    format?: 'json' | 'csv',
  }): CancelablePromise<SavedInsightResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/run',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'format': format,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Register event names and property keys before their first event.
   * An event of a visitor who has not signed up can only use registered names and keys. An event that names a customer registers its own; this registers them without one. All or nothing: 409 analytics_event_name_limit or analytics_property_key_limit registers none. Registering a known name changes nothing. Requires product analytics on a plan that keeps analytics.
   * @returns InsightEventNamesRegistered The registered names and keys, sorted.
   * @throws ApiError
   */
  public static registerProjectInsightEventNames({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: RegisterInsightEventNamesRequest,
  }): CancelablePromise<InsightEventNamesRegistered> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/event-names',
      path: {
        'slug': slug,
        'environment': environment,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the environment's event history imports.
   * Newest first, with this month's import allowance and the earliest event time an import can hold. Requires product analytics on a plan that keeps analytics.
   * @returns InsightImportList The environment's imports.
   * @throws ApiError
   */
  public static listProjectInsightImports({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<InsightImportList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/imports',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Start an event history import, or continue one.
   * The fingerprint identifies the imported files. Starting the same fingerprint and settings again returns the import that exists, and its next_batch says where to go on; the same fingerprint with other settings is 409 analytics_import_exists. The range is fixed when the import starts: from is no earlier than the plan's retention, at most 90 days ago, and until no later than now. An environment lists at most 100 imports (409 analytics_import_limit).
   * @returns InsightImport The started or existing import.
   * @throws ApiError
   */
  public static startProjectInsightImport({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: StartInsightImportRequest,
  }): CancelablePromise<InsightImport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/imports',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Undo an event history import.
   * Deletes up to 10000 of the import's events. Repeat the request until done is true; the import then disappears and its events return to the allowance of the month it started in.
   * @returns InsightImportDeletion How many events this request deleted.
   * @throws ApiError
   */
  public static deleteProjectInsightImport({
    slug,
    environment,
    id,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * ID of the import to undo.
     */
    id: string,
  }): CancelablePromise<InsightImportDeletion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/imports/{id}',
      path: {
        'slug': slug,
        'environment': environment,
        'id': id,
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
   * Add a batch of past events to an import.
   * Batches are numbered from 0 and stored in order: a batch the import already holds adds nothing (replayed), and one past next_batch is 409 analytics_import_out_of_order. Events outside the import's range or that POST /v1/events would refuse are dropped as invalid. An event whose customer the account does not have is kept under its subject, and dropped as unknown_customer without one. A batch that does not fit this month's import allowance is refused whole with 402 analytics_import_quota_exceeded. Imported events count in reports only, never in experiments, cohorts or export destinations.
   * @returns InsightImportBatchResult The import after the batch.
   * @throws ApiError
   */
  public static addProjectInsightImportBatch({
    slug,
    environment,
    id,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * ID of the import to add to.
     */
    id: string,
    requestBody: InsightImportBatchRequest,
  }): CancelablePromise<InsightImportBatchResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/imports/{id}/batches',
      path: {
        'slug': slug,
        'environment': environment,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the environment's analytics ingest keys.
   * Active server and browser ingest keys with their display prefix, allowed origins and last use; never the keys. Requires product analytics on a plan that keeps analytics.
   * @returns AnalyticsIngestKeyList The environment's active ingest keys.
   * @throws ApiError
   */
  public static listProjectAnalyticsIngestKeys({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<AnalyticsIngestKeyList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/keys',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Create an analytics ingest key.
   * A server key (gik_s_) is a secret for POST /v1/events from any backend. A browser key (gik_p_) is publishable: analytics events only, from 1 to 10 allowed https origins (http only for localhost). The key is returned once. At most 10 active keys per environment (409 analytics_ingest_key_limit).
   * @returns AnalyticsIngestKey The created key, with the key itself.
   * @throws ApiError
   */
  public static createProjectAnalyticsIngestKey({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: CreateAnalyticsIngestKeyRequest,
  }): CancelablePromise<AnalyticsIngestKey> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/keys',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Revoke an analytics ingest key.
   * Events sent with the key are refused from then on.
   * @returns void
   * @throws ApiError
   */
  public static revokeProjectAnalyticsIngestKey({
    slug,
    environment,
    id,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Ingest key ID.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/keys/{id}',
      path: {
        'slug': slug,
        'environment': environment,
        'id': id,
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
   * Read the environment's analytics settings.
   * @returns AnalyticsSettings The environment's analytics settings.
   * @throws ApiError
   */
  public static getProjectAnalyticsSettings({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<AnalyticsSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/settings',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Change the environment's analytics settings.
   * request_events turns each request the environment's apps serve to a verified customer into a gregale.request event (route, method and status properties; latency as the value), from that moment on. Request events count toward the monthly event quota.
   * @returns AnalyticsSettings The updated settings.
   * @throws ApiError
   */
  public static updateProjectAnalyticsSettings({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: UpdateAnalyticsSettingsRequest,
  }): CancelablePromise<AnalyticsSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/projects/{slug}/environments/{environment}/insights/settings',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Download the environment's raw analytics events.
   * Read-only. One NDJSON page of up to 10,000 events, oldest id first, within the plan's analytics retention. A full page names the next cursor in the X-Gregale-Next-Cursor header.
   * @returns string One page of events, one AnalyticsExportEvent per line.
   * @throws ApiError
   */
  public static exportProjectAnalyticsEvents({
    slug,
    environment,
    from,
    until,
    event,
    cursor,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * RFC 3339 start; default 7 days ago.
     */
    from?: string,
    /**
     * RFC 3339 end; default now.
     */
    until?: string,
    /**
     * Only this event.
     */
    event?: string,
    /**
     * The previous page's X-Gregale-Next-Cursor.
     */
    cursor?: string,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/export',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
        'until': until,
        'event': event,
        'cursor': cursor,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * List the environment's analytics export destinations.
   * Bucket and webhook exports with their progress and last error; never their secrets.
   * @returns AnalyticsExportDestinationList The environment's export destinations.
   * @throws ApiError
   */
  public static listProjectAnalyticsExportDestinations({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<AnalyticsExportDestinationList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/export/destinations',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Create an analytics export destination.
   * A bucket (any S3-compatible service) gets each complete UTC day as gzipped NDJSON at <prefix>/environment=<slug>/date=YYYY-MM-DD/events-<n>.ndjson.gz. A webhook gets new events every minute in signed batches of up to 500; its signing secret is returned once. Secrets are sealed at rest; the target must pass the egress check. At most 5 per environment (409 analytics_export_destination_limit).
   * @returns AnalyticsExportDestination The created destination.
   * @throws ApiError
   */
  public static createProjectAnalyticsExportDestination({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: CreateAnalyticsExportDestinationRequest,
  }): CancelablePromise<AnalyticsExportDestination> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/export/destinations',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Delete an analytics export destination.
   * Nothing more is sent to it.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectAnalyticsExportDestination({
    slug,
    environment,
    name,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Destination name.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/export/destinations/{name}',
      path: {
        'slug': slug,
        'environment': environment,
        'name': name,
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
   * CORS preflight for browser analytics events.
   * Allows POST with Authorization and Content-Type from any origin; the POST itself checks the browser key's allowed origins.
   * @returns void
   * @throws ApiError
   */
  public static preflightAnalyticsEvents(): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'OPTIONS',
      url: '/v1/events',
    });
  }
  /**
   * Send analytics events with an ingest key.
   * Events from any backend (server key) or a browser (browser key, from its allowed origins). Each event names its customer by customer_id or customer_ref (the platform tenant's external reference); unknown customers are dropped. With a browser key an event that carries a subject may name no customer, where anonymous visitors are enabled; it counts in subject insights only. Names starting gregale. are reserved and counted invalid. A server key sent with an Origin header is refused. Accepted events count against the monthly event quota; browser events never feed experiments or cohorts. Each key sends at most 20 batches a second.
   * @returns FlagEventsResponse What happened to each ingested event, and this month's event usage unless a browser key sent them.
   * @throws ApiError
   */
  public static postAnalyticsEvents({
    requestBody,
  }: {
    requestBody: IngestEventsRequest,
  }): CancelablePromise<FlagEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/events',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * List the environment's cohorts.
   * Saved cohorts with their definition, member count, the plan's member bound and the last refresh. Flag rules target a cohort with the gregale.cohort attribute. Requires product analytics.
   * @returns InsightCohortList The environment's cohorts.
   * @throws ApiError
   */
  public static listProjectInsightCohorts({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<InsightCohortList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/cohorts',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Save a cohort.
   * Members are computed within a minute, then hourly. Events sent with a browser key do not count. At most 20 cohorts per environment (409 analytics_cohort_limit); members per cohort are bounded by plan (Hobby 1,000, Pro 10,000, Scale 100,000).
   * @returns InsightCohort The saved cohort, before its first refresh.
   * @throws ApiError
   */
  public static createProjectInsightCohort({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightCohortRequest,
  }): CancelablePromise<InsightCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/cohorts',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read one cohort.
   * A cohort's definition, member count and last refresh; a failed refresh keeps the previous members and reports refresh_error.
   * @returns InsightCohort The cohort.
   * @throws ApiError
   */
  public static getProjectInsightCohort({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Cohort key.
     */
    key: string,
  }): CancelablePromise<InsightCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/cohorts/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
   * Change a cohort's settings.
   * Turns membership events on or off. Requires deploy write scope and MFA.
   * @returns InsightCohort The changed cohort.
   * @throws ApiError
   */
  public static updateProjectInsightCohort({
    slug,
    environment,
    key,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the cohort to change.
     */
    key: string,
    requestBody: InsightCohortUpdate,
  }): CancelablePromise<InsightCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/projects/{slug}/environments/{environment}/cohorts/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Delete a cohort.
   * Rules that target the cohort stop matching its customers within a minute.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectInsightCohort({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the cohort to delete.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/cohorts/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
   * Recompute a cohort now.
   * Asks for the cohort's members to be recomputed on the next reconciler pass instead of at the hourly refresh.
   * @returns InsightCohort The refresh is requested.
   * @throws ApiError
   */
  public static refreshProjectInsightCohort({
    slug,
    environment,
    key,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the cohort to recompute.
     */
    key: string,
  }): CancelablePromise<InsightCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/cohorts/{key}/refresh',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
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
   * Report conversion events for flag experiments.
   * Requires the same workload identity as getRuntimeFlags. Account, app and environment come from the token. Each event names the verified customer of the request it belongs to; events for customers that are not active platform tenants of the account are dropped. Accepted events count against the plan's monthly event quota (FlagEventsPerMonth); events over quota are dropped and counted, never billed.
   * @returns FlagEventsResponse What happened to each event of the batch, and the month's usage.
   * @throws ApiError
   */
  public static postRuntimeFlagEvents({
    requestBody,
    xFaasFlagsCapabilities,
  }: {
    requestBody: FlagEventsRequest,
    /**
     * Comma-separated optional runtime SDK capabilities. SDKs that report events advertise track-v1; SDKs that send subject, properties and flags also advertise track-v2.
     */
    xFaasFlagsCapabilities?: string,
  }): CancelablePromise<FlagEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/runtime/flags/events',
      headers: {
        'X-Faas-Flags-Capabilities': xFaasFlagsCapabilities,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * List recently observed product events.
   * Lists event names and their latest occurrence in the last seven days for the selected project environment.
   * @returns any Observation window and event names, newest first.
   * @throws ApiError
   */
  public static getProjectInsightEventCatalog({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<{
    from: string;
    until: string;
    events: Array<{
      name: string;
      last_seen: string;
    }>;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/event-catalog',
      path: {
        'slug': slug,
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * Explore event paths after a starting event (POST /insights/paths).
   * Counts unique accounts and their first three follow-up events within 30 minutes of the first matching starting event. Accounts with incomplete windows are reported separately. Use a shorter lookback for a starting event with over 50000 accounts.
   * @returns InsightEventPaths Explore event paths after a starting event.
   * @throws ApiError
   */
  public static queryProjectEventPaths({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightEventPathsRequest,
  }): CancelablePromise<InsightEventPaths> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/paths',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the accounts in an event path branch (POST /insights/paths/accounts).
   * Use the effective query window returned with the event paths. Counts cover all matching accounts across pages.
   * @returns InsightEventPathAccountsPage List the accounts in an event path branch.
   * @throws ApiError
   */
  public static listProjectEventPathAccounts({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightEventPathAccountsRequest,
  }): CancelablePromise<InsightEventPathAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/paths/accounts',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare event trends for two live cohorts.
   * Counts events and distinct accounts from the same event snapshot, with one date range and calendar interval for both cohorts. Each cohort counts its members independently.
   * @returns InsightTrendComparison Both series with the cohort membership used for each.
   * @throws ApiError
   */
  public static compareProjectInsightTrendCohorts({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendComparisonRequest,
  }): CancelablePromise<InsightTrendComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/events/compare',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare trends for two tracked events.
   * Counts two events and their distinct accounts from one snapshot, with a shared calendar interval and range. An optional live cohort filters both events.
   * @returns InsightTrendComparison The primary and comparison event series with aligned buckets.
   * @throws ApiError
   */
  public static compareProjectInsightTrendEvents({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendEventPairRequest,
  }): CancelablePromise<InsightTrendComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/events/pair',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare event metrics with the previous complete period.
   * Compares equal windows of complete UTC days or Monday-start weeks. Both use the same filters and are shortened equally when retained raw history limits the lookback.
   * @returns InsightTrendPeriodComparison The current and previous windows with the series in each.
   * @throws ApiError
   */
  public static compareProjectInsightTrendPeriods({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendPeriodRequest,
  }): CancelablePromise<InsightTrendPeriodComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/events/periods',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare event metrics before and after a project release.
   * Compares the full 24 hours on either side of a recorded project activation using identical filters and cohorts. Both windows must be complete and retained.
   * @returns InsightTrendReleaseComparison The recorded activation and the before and after event series.
   * @throws ApiError
   */
  public static compareProjectInsightTrendRelease({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendReleaseRequest,
  }): CancelablePromise<InsightTrendReleaseComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/events/release-comparison',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List tracked product events for one customer account.
   * Returns up to 50 events, newest first, within a range clipped to available raw history. Use the cursor with the same account, range and event filter to load older events.
   * @returns InsightAccountActivityPage Events and their recorded properties.
   * @throws ApiError
   */
  public static getProjectInsightAccountActivity({
    slug,
    environment,
    customer,
    from,
    until,
    event,
    cursor,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Customer account ID for GET /insights/accounts/{customer}/activity.
     */
    customer: string,
    /**
     * Range start (RFC 3339) for GET /insights/accounts/{customer}/activity.
     */
    from: string,
    /**
     * Range end (RFC 3339) for GET /insights/accounts/{customer}/activity.
     */
    until: string,
    /**
     * Exact tracked event name.
     */
    event?: string,
    /**
     * Cursor returned by the previous page for GET /insights/accounts/{customer}/activity.
     */
    cursor?: string,
  }): CancelablePromise<InsightAccountActivityPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity',
      path: {
        'slug': slug,
        'environment': environment,
        'customer': customer,
      },
      query: {
        'from': from,
        'until': until,
        'event': event,
        'cursor': cursor,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the accounts behind an event trend period.
   * Counts matching events and gives their first and last timestamps per account in the exact effective period from the report. Requires raw event history. Each page contains up to 25 accounts in account ID order.
   * @returns InsightEventAccountsPage Matching account activity and bucket totals.
   * @throws ApiError
   */
  public static postProjectInsightEventAccounts({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightEventAccountsRequest,
  }): CancelablePromise<InsightEventAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/events/accounts',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare two periods of funnel entries.
   * Two adjacent, equally long entry windows. The latest entry window ends one conversion window before the request time, so every entrant has the full time to convert.
   * @returns InsightFunnelPeriodComparison Conversion and step timing for the two entry windows.
   * @throws ApiError
   */
  public static postProjectInsightFunnelPeriods({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelPeriodRequest,
  }): CancelablePromise<InsightFunnelPeriodComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel/periods',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the customer accounts behind a funnel step.
   * Uses the same step order, conversion window and event filters as the funnel aggregate. Supply one cohort and its membership timestamp to inspect a live cohort result. Each page contains up to 25 accounts and their matched funnel events. A missing next step can include accounts whose conversion window is still open.
   * @returns InsightFunnelAccountsPage A page of matching customer accounts.
   * @throws ApiError
   */
  public static postProjectInsightFunnelAccounts({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelAccountsRequest,
  }): CancelablePromise<InsightFunnelAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel/accounts',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Rank first subsequent tracked events after a missed funnel step.
   * Includes accounts whose conversion window closed by the funnel report end. Uses the report end as the cutoff for subsequent events. The optional accounts_for key returns the accounts behind a ranked path.
   * @returns InsightFunnelDropOffResult Ranked drop-off paths and an optional page of accounts.
   * @throws ApiError
   */
  public static postProjectInsightFunnelDropOff({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelDropOffRequest,
  }): CancelablePromise<InsightFunnelDropOffResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel/drop-off',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List saved account cohorts for the environment.
   * @returns InsightSavedAccountCohortList Saved account cohorts with their capture metadata.
   * @throws ApiError
   */
  public static listProjectInsightSavedAccountCohorts({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<InsightSavedAccountCohortList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved-cohorts',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Save the accounts in a funnel drop-off path.
   * Captures the complete account membership in the selected path at save time.
   * @returns InsightSavedAccountCohort Captured cohort.
   * @throws ApiError
   */
  public static createProjectInsightSavedAccountCohort({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightSavedAccountCohortRequest,
  }): CancelablePromise<InsightSavedAccountCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved-cohorts',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `A cohort already has this name, the environment is at its cohort limit, or accounts changed during capture.`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Delete a saved account cohort.
   * Removes its members, pending follow-up and recovery closeouts, and queued notifications. Dashboard cards that pinned it show it as unavailable.
   * @returns void
   * @throws ApiError
   */
  public static deleteSavedAccountCohort({
    slug,
    environment,
    cohortId,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * ID of the saved cohort to delete.
     */
    cohortId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}',
      path: {
        'slug': slug,
        'environment': environment,
        'cohort_id': cohortId,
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
   * Read the return count for a saved retention follow-up cohort.
   * @returns RetentionFollowUpProgress Follow-up progress or the immutable closeout result when finalized.
   * @throws ApiError
   */
  public static getRetentionFollowUp({
    slug,
    environment,
    cohortId,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved cohort ID for GET /insights/saved-cohorts/{cohort_id}/retention-follow-up.
     */
    cohortId: string,
  }): CancelablePromise<RetentionFollowUpProgress> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}/retention-follow-up',
      path: {
        'slug': slug,
        'environment': environment,
        'cohort_id': cohortId,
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
   * Compare retention for two saved account cohorts.
   * Reports overall retention for both cohorts using the same effective lookback and completed-period cutoff.
   * @returns InsightRetentionComparison Overall retention for each saved cohort.
   * @throws ApiError
   */
  public static postProjectInsightRetentionComparison({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightRetentionComparisonRequest,
  }): CancelablePromise<InsightRetentionComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/retention/compare',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the customer accounts behind a retention cell.
   * Applies the retention report's first-event, grouping and completed-period eligibility rules. Only customer units are supported. Select one cohort and its membership timestamp when inspecting a live cohort result.
   * @returns InsightRetentionAccountsPage Counts and a page of accounts for the selected outcome.
   * @throws ApiError
   */
  public static postProjectInsightRetentionAccounts({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightRetentionAccountsRequest,
  }): CancelablePromise<InsightRetentionAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/retention/accounts',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read the production funnel release monitor.
   * The monitor is null when disabled.
   * @returns FunnelReleaseMonitorResponse The production monitor settings.
   * @throws ApiError
   */
  public static getFunnelReleaseMonitor({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FunnelReleaseMonitorResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Configure the production funnel release monitor.
   * Configure one saved funnel and one notification channel. New releases or deploys are checked after one full entry day and conversion window.
   * @returns FunnelReleaseMonitorResponse The production monitor settings (PUT /insights/funnel-release-monitor).
   * @throws ApiError
   */
  public static putFunnelReleaseMonitor({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: FunnelReleaseMonitorSettings,
  }): CancelablePromise<FunnelReleaseMonitorResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Disable production funnel release monitoring.
   * Saved release reviews are retained.
   * @returns void
   * @throws ApiError
   */
  public static deleteFunnelReleaseMonitor({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor',
      path: {
        'slug': slug,
        'environment': environment,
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
   * List the 50 most recent product analytics release reviews.
   * @returns AnalyticsReleaseReviewList Review summaries in newest-first order.
   * @throws ApiError
   */
  public static listFunnelReleaseReviews({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<AnalyticsReleaseReviewList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Capture a saved funnel or week-one account retention for a flag rollout.
   * Requires deploy-write access and MFA when configured. Funnel reviews use the current flag publication and request telemetry. Retention reviews can use older publications and attribute accounts to the flag recorded on their first event. Week-one return windows close as of the capture time.
   * @returns AnalyticsReleaseReview The immutable review snapshot.
   * @throws ApiError
   */
  public static createFunnelReleaseReview({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: AnalyticsReleaseReviewRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read a saved product analytics release review.
   * @returns AnalyticsReleaseReview The captured window, report definition and aggregate evidence.
   * @throws ApiError
   */
  public static getFunnelReleaseReview({
    slug,
    environment,
    review,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for /insights/release-reviews/{review}.
     */
    review: string,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare the next events of accounts that dropped off around a release.
   * Uses the saved review’s entry periods, steps, and optional segment. Looks for the first event within each account’s full conversion window and uses one set of top events across both periods.
   * @returns ReleaseFunnelDropOffComparison Before- and after-release drop-off paths.
   * @throws ApiError
   */
  public static compareReleaseFunnelDropOff({
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/funnel/drop-off.
     */
    review: string,
    requestBody: ReleaseFunnelDropOffRequest,
  }): CancelablePromise<ReleaseFunnelDropOffComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List accounts in one drop-off path from a release review.
   * Uses the same captured entry period and conversion windows as the comparison.
   * @returns InsightFunnelAccountsPage The path accounts in the selected period.
   * @throws ApiError
   */
  public static listReleaseFunnelDropOffAccounts({
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/funnel/drop-off/accounts.
     */
    review: string,
    requestBody: ReleaseFunnelDropOffAccountsRequest,
  }): CancelablePromise<InsightFunnelAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List recovery reports attached to a saved release review.
   * @returns ReleaseRecoveryList Release recovery data.
   * @throws ApiError
   */
  public static listReleaseRecoveries({
    slug,
    environment,
    review,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries.
     */
    review: string,
  }): CancelablePromise<ReleaseRecoveryList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Capture an after-release drop-off path as a fixed recovery cohort.
   * @returns ReleaseRecovery Release recovery data (POST /insights/release-reviews/{review}/recoveries).
   * @throws ApiError
   */
  public static createReleaseRecovery({
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/recoveries.
     */
    review: string,
    requestBody: CreateReleaseRecoveryRequest,
  }): CancelablePromise<ReleaseRecovery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read the same cohort’s recovery within seven days after the selected fix.
   * @returns ReleaseRecoveryDetail Release recovery data (GET /insights/release-reviews/{review}/recoveries/{recovery}).
   * @throws ApiError
   */
  public static getReleaseRecovery({
    slug,
    environment,
    review,
    recovery,
    validationActivationId,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}.
     */
    recovery: string,
    /**
     * Preview validation windows for this fix activation. Returns validation setup without computing recovery progress.
     */
    validationActivationId?: string,
  }): CancelablePromise<ReleaseRecoveryDetail> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'validation_activation_id': validationActivationId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List accounts for one outcome of a saved release recovery report.
   * @returns ReleaseRecoveryAccountsPage A page of accounts and their first matching completion when recovered.
   * @throws ApiError
   */
  public static listReleaseRecoveryAccounts({
    slug,
    environment,
    review,
    recovery,
    activationId,
    observedUntil,
    outcome,
    after,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts.
     */
    recovery: string,
    /**
     * Fix activation on the recovery report.
     */
    activationId: string,
    /**
     * Observation cutoff from the recovery report. Reuse it across pages.
     */
    observedUntil: string,
    /**
     * Which validation accounts to list, recovered or remaining for GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts.
     */
    outcome: 'recovered' | 'remaining',
    /**
     * Cursor from the previous page.
     */
    after?: string,
  }): CancelablePromise<ReleaseRecoveryAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'observed_until': observedUntil,
        'outcome': outcome,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Select the fix release that starts the recovery window.
   * @returns ReleaseRecovery Release recovery data (PUT /insights/release-reviews/{review}/recoveries/{recovery}/fix).
   * @throws ApiError
   */
  public static setReleaseRecoveryFix({
    slug,
    environment,
    review,
    recovery,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/fix.
     */
    review: string,
    /**
     * Release recovery ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/fix.
     */
    recovery: string,
    requestBody: SetReleaseRecoveryFixRequest,
  }): CancelablePromise<ReleaseRecovery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save a comparison of the original drop-off path around the selected fix.
   * Compares the configured number of full entry days on each side of the fix, after both conversion windows close. Excludes the fixed recovery cohort. Returns the same saved result for repeated requests for that fix.
   * @returns ReleaseRecoveryValidation Saved fix validation result.
   * @returns FunnelReleaseComparisonPending The full conversion window for post-fix entrants is still open.
   * @throws ApiError
   */
  public static validateReleaseRecoveryFix({
    slug,
    environment,
    review,
    recovery,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation.
     */
    review: string,
    /**
     * Release recovery ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation.
     */
    recovery: string,
    requestBody: CreateReleaseRecoveryValidationRequest,
  }): CancelablePromise<ReleaseRecoveryValidation | FunnelReleaseComparisonPending> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List post-fix drop-off accounts for a segment in a saved comparison.
   * Replays the saved post-fix window and segment. Returns accounts when retained activity reproduces the saved path count.
   * @returns InsightFunnelAccountsPage Post-fix accounts that followed the measured drop-off path in this segment.
   * @throws ApiError
   */
  public static listReleaseRecoveryValidationAccounts({
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    after,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts.
     */
    recovery: string,
    /**
     * Fix activation on the saved comparison.
     */
    activationId: string,
    /**
     * Zero-based index in the saved segment rows.
     */
    segmentIndex: number,
    /**
     * Cursor from the previous page (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts).
     */
    after?: string,
  }): CancelablePromise<InsightFunnelAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare how often affected accounts return before and after a fix.
   * Uses the saved post-fix entry window and an equally long earlier entry window for the selected segment. The earlier window gives each baseline account time to complete conversion and follow-up before activation. Both sides use the saved missed step and the same follow-up length.
   * @returns ReleaseRecoveryValidationRetention Return counts, eligibility, and overlap for the two saved groups.
   * @throws ApiError
   */
  public static compareReleaseRecoveryValidationRetention({
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
    after,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention.
     */
    recovery: string,
    /**
     * Fix activation ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention.
     */
    followUpDays: 1 | 3 | 7,
    /**
     * Cursor for the next page of overlapping accounts.
     */
    after?: string,
  }): CancelablePromise<ReleaseRecoveryValidationRetention> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Schedule a fix retention snapshot.
   * Saves one immutable comparison with a fully pre-fix baseline when follow-up is complete. An optional target is fixed when the capture is scheduled. Repeating the request returns the existing capture, including any previously saved comparison.
   * @returns ReleaseRetentionCapture The scheduled, saved, or unavailable capture.
   * @throws ApiError
   */
  public static scheduleReleaseRecoveryRetention({
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule.
     */
    review: string,
    /**
     * Release recovery ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule.
     */
    recovery: string,
    /**
     * Fix activation ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule.
     */
    followUpDays: 1 | 3 | 7,
    requestBody?: {
      target?: ReleaseRetentionTarget;
    },
  }): CancelablePromise<ReleaseRetentionCapture> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read one saved fix retention comparison.
   * Returns the original aggregate capture independently of retained events.
   * @returns ReleaseRecoveryRetentionSnapshot The saved aggregate comparison.
   * @throws ApiError
   */
  public static getReleaseRecoveryRetentionSnapshot({
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    recovery: string,
    /**
     * Fix activation ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    followUpDays: 1 | 3 | 7,
  }): CancelablePromise<ReleaseRecoveryRetentionSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Save the completed fix retention comparison.
   * Keeps the first aggregate capture for this activation, segment and duration. The comparison must match the live result and have completed follow-up.
   * @returns ReleaseRecoveryRetentionSnapshot The saved aggregate comparison (PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot).
   * @throws ApiError
   */
  public static saveReleaseRecoveryRetentionSnapshot({
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    review: string,
    /**
     * Release recovery ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    recovery: string,
    /**
     * Fix activation ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot.
     */
    followUpDays: 1 | 3 | 7,
    requestBody: SaveReleaseRecoveryRetentionSnapshotRequest,
  }): CancelablePromise<ReleaseRecoveryRetentionSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the post-fix affected accounts in a segment as a cohort.
   * Captures the full matching group after checking that retained events reproduce the saved count. The snapshot records its source comparison and can be used in Retention.
   * @returns InsightSavedAccountCohort Saved account cohort.
   * @throws ApiError
   */
  public static createReleaseRecoveryValidationCohort({
    slug,
    environment,
    review,
    recovery,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort.
     */
    review: string,
    /**
     * Release recovery ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort.
     */
    recovery: string,
    requestBody: CreateReleaseRecoveryValidationCohortRequest,
  }): CancelablePromise<InsightSavedAccountCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List returned or missed accounts for a saved retention review variant.
   * Uses the review's saved cohort enrollment window, flag attribution and observation cutoff. Account details use events still available in the project environment.
   * @returns InsightRetentionAccountsPage A page of accounts matching the requested week-one outcome.
   * @throws ApiError
   */
  public static postRetentionReleaseAccounts({
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for /insights/release-reviews/{review}/retention/accounts.
     */
    review: string,
    requestBody: RetentionReleaseAccountsRequest,
  }): CancelablePromise<InsightRetentionAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts',
      path: {
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List dashboards in this environment (GET /insights/dashboards).
   * @returns AnalyticsDashboardList List dashboards in this environment.
   * @throws ApiError
   */
  public static listProjectAnalyticsDashboards({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<AnalyticsDashboardList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/dashboards',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Create a named dashboard (POST /insights/dashboards).
   * @returns AnalyticsDashboard Create a named dashboard.
   * @throws ApiError
   */
  public static createProjectAnalyticsDashboard({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: AnalyticsDashboardCreateRequest,
  }): CancelablePromise<AnalyticsDashboard> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/dashboards',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Replace the dashboard’s ordered report list or rename it.
   * @returns AnalyticsDashboard Replace the dashboard’s ordered report list.
   * @throws ApiError
   */
  public static updateProjectAnalyticsDashboard({
    slug,
    environment,
    dashboard,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Analytics dashboard ID for PUT /insights/dashboards/{dashboard}.
     */
    dashboard: string,
    requestBody: AnalyticsDashboardUpdateRequest,
  }): CancelablePromise<AnalyticsDashboard> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}',
      path: {
        'slug': slug,
        'environment': environment,
        'dashboard': dashboard,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Delete a dashboard.
   * Deletes the dashboard. Its pinned reports and saved cohorts are kept.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectAnalyticsDashboard({
    slug,
    environment,
    dashboard,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * ID of the dashboard to delete.
     */
    dashboard: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}',
      path: {
        'slug': slug,
        'environment': environment,
        'dashboard': dashboard,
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
   * List the available notification channels for saved insights.
   * Requires permission to edit the project's saved insights. Returns display names and IDs for channels in the account namespace that owns the report.
   * @returns SavedInsightChannel Available notification channels.
   * @throws ApiError
   */
  public static listSavedInsightChannels({
    slug,
    environment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<Array<SavedInsightChannel>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/notification-channels',
      path: {
        'slug': slug,
        'environment': environment,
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
   * List a saved funnel’s regression alert transitions, most recent first.
   * @returns FunnelAlertHistoryPage A page of funnel regression alert transitions.
   * @throws ApiError
   */
  public static listSavedFunnelAlerts({
    slug,
    environment,
    key,
    before,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key.
     */
    key: string,
    /**
     * Cursor returned by the previous page.
     */
    before?: string,
  }): CancelablePromise<FunnelAlertHistoryPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'before': before,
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
   * Read the saved comparison that triggered a retention regression alert.
   * @returns RetentionAlertSnapshot The saved comparison and evaluated alert rule.
   * @throws ApiError
   */
  public static getSavedRetentionAlert({
    slug,
    environment,
    key,
    alertId,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved retention report key.
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/retention-alert-history/{alert_id}.
     */
    alertId: string,
  }): CancelablePromise<RetentionAlertSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * List the accounts saved as missed for a segment of the latest retention alert cohort.
   * @returns RetentionAlertAccountsPage A page of the accounts saved as missed when the breach fired.
   * @throws ApiError
   */
  public static getSavedRetentionAlertAccounts({
    slug,
    environment,
    key,
    alertId,
    segment,
    after,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved retention report key (GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts.
     */
    alertId: string,
    /**
     * Zero-based row index in the saved segment breakdown.
     */
    segment: number,
    /**
     * Cursor returned by the previous page (GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts).
     */
    after?: string,
  }): CancelablePromise<RetentionAlertAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'segment': segment,
      },
      query: {
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Save a retention alert segment's missed accounts as a follow-up cohort.
   * @returns InsightSavedAccountCohort Captured cohort and its retention alert source.
   * @throws ApiError
   */
  public static saveRetentionFollowUpCohort({
    slug,
    environment,
    key,
    alertId,
    segment,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved report key for POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort.
     */
    key: string,
    /**
     * Alert snapshot ID for POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort.
     */
    alertId: string,
    /**
     * Zero-based row index in the saved segment breakdown (POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort).
     */
    segment: number,
    requestBody: SaveRetentionFollowUpRequest,
  }): CancelablePromise<InsightSavedAccountCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'segment': segment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read the saved comparison for a funnel alert transition.
   * @returns FunnelAlertSnapshot The comparison as evaluated.
   * @throws ApiError
   */
  public static getSavedFunnelAlert({
    slug,
    environment,
    key,
    alertId,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/alert-history/{alert_id}).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/alert-history/{alert_id}.
     */
    alertId: string,
  }): CancelablePromise<FunnelAlertSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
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
   * Compare the saved funnel before and after a captured release.
   * Equal entry periods have fully observed conversion windows. The before cohort finishes converting before the release. Reports the latest other release within the observation interval.
   * @returns FunnelReleaseComparisonPreview The before-and-after funnel and any overlapping release.
   * @throws ApiError
   */
  public static compareSavedFunnelAlertRelease({
    slug,
    environment,
    key,
    alertId,
    activation,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}.
     */
    alertId: string,
    /**
     * Release activation ID captured with the alert.
     */
    activation: string,
  }): CancelablePromise<FunnelReleaseComparisonPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'activation': activation,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the displayed funnel release comparison to Release reviews.
   * Stores the signed comparison exactly as shown. Submitting the same capture returns the existing review.
   * @returns AnalyticsReleaseReview The existing saved comparison.
   * @throws ApiError
   */
  public static saveFunnelAlertReleaseComparison({
    slug,
    environment,
    key,
    alertId,
    activation,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}).
     */
    key: string,
    /**
     * Alert snapshot ID for POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}.
     */
    alertId: string,
    /**
     * Release activation ID captured with the alert (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}).
     */
    activation: string,
    requestBody: SaveFunnelReleaseComparisonRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'activation': activation,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Compare the saved funnel before and after a release in the environment.
   * Uses equal entry periods with full conversion windows, the saved steps and primary cohort, and an optional entry property. Reports the latest other release within the observation interval.
   * @returns SavedFunnelReleaseComparisonPreview The before-and-after funnel and any overlapping release (GET /insights/saved/{key}/release-comparison/{activation}).
   * @returns FunnelReleaseComparisonPending The first full after-release entry day still has time to convert.
   * @throws ApiError
   */
  public static compareSavedFunnelRelease({
    slug,
    environment,
    key,
    activation,
    segmentProperty,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/release-comparison/{activation}).
     */
    key: string,
    /**
     * Release activation ID in this environment.
     */
    activation: string,
    /**
     * Optional property on the matched entry event.
     */
    segmentProperty?: string,
  }): CancelablePromise<SavedFunnelReleaseComparisonPreview | FunnelReleaseComparisonPending> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'activation': activation,
      },
      query: {
        'segment_property': segmentProperty,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the displayed funnel release comparison to Release reviews (POST /insights/saved/{key}/release-comparison/{activation}).
   * Stores the signed comparison exactly as shown. Submitting the same capture returns the existing review (POST /insights/saved/{key}/release-comparison/{activation}).
   * @returns AnalyticsReleaseReview The existing saved comparison (POST /insights/saved/{key}/release-comparison/{activation}).
   * @throws ApiError
   */
  public static saveSavedFunnelReleaseComparison({
    slug,
    environment,
    key,
    activation,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (POST /insights/saved/{key}/release-comparison/{activation}).
     */
    key: string,
    /**
     * Release activation ID in this environment (POST /insights/saved/{key}/release-comparison/{activation}).
     */
    activation: string,
    requestBody: SaveFunnelReleaseComparisonRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'activation': activation,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * List recent deploys in the environment that a saved funnel can be compared around.
   * The newest 50 deploys within the plan's event retention. Each entry is the moment one deployment of an app took all traffic from a different one, so an app's first deploy and a canary that was given up are absent. Requires the funnel_deployment_comparison platform flag.
   * @returns DeploymentTrafficChangeList Recent deploys, newest first.
   * @throws ApiError
   */
  public static listDeploymentTrafficChanges({
    slug,
    environment,
    app,
    deployment,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Only deploys of this app (slug).
     */
    app?: string,
    /**
     * Only the entries of this deployment ID.
     */
    deployment?: string,
  }): CancelablePromise<DeploymentTrafficChangeList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/deployment-changes',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'app': app,
        'deployment': deployment,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Compare the saved funnel before and after a deploy.
   * Uses equal entry periods with full conversion windows. After a canary, entrants from the shared-traffic period count on neither side. Names other deploys in the project, and the latest project release, within the observed periods, because either could explain a change.
   * @returns FunnelDeploymentComparisonPreview The before-and-after funnel and any overlapping deploys.
   * @returns FunnelReleaseComparisonPending The first full entry day after the deploy still has time to convert.
   * @throws ApiError
   */
  public static compareFunnelDeployment({
    slug,
    environment,
    key,
    change,
    segmentProperty,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/deployment-comparison/{change}).
     */
    key: string,
    /**
     * Deploy ID from GET /insights/deployment-changes (GET /insights/saved/{key}/deployment-comparison/{change}).
     */
    change: string,
    /**
     * Optional property on the matched entry event (GET /insights/saved/{key}/deployment-comparison/{change}).
     */
    segmentProperty?: string,
  }): CancelablePromise<FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'change': change,
      },
      query: {
        'segment_property': segmentProperty,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the displayed deploy comparison to Release reviews.
   * Stores the signed comparison exactly as shown. Submitting the same capture returns the existing review (POST /insights/saved/{key}/deployment-comparison/{change}).
   * @returns AnalyticsReleaseReview The existing saved comparison (POST /insights/saved/{key}/deployment-comparison/{change}).
   * @throws ApiError
   */
  public static saveFunnelDeploymentComparison({
    slug,
    environment,
    key,
    change,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (POST /insights/saved/{key}/deployment-comparison/{change}).
     */
    key: string,
    /**
     * Deploy ID from GET /insights/deployment-changes (POST /insights/saved/{key}/deployment-comparison/{change}).
     */
    change: string,
    requestBody: SaveFunnelReleaseComparisonRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
        'change': change,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * List recently observed product events in a company project.
   * Lists event names and their latest occurrence in the last seven days for the selected project environment (GET /insights/event-catalog in a company project).
   * @returns any Observation window and event names, newest first (GET /insights/event-catalog in a company project).
   * @throws ApiError
   */
  public static orgGetProjectInsightEventCatalog({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<{
    from: string;
    until: string;
    events: Array<{
      name: string;
      last_seen: string;
    }>;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/event-catalog',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * Read a product analytics event series in a company project.
   * Counts, distinct units and summed value of one track() event per time bucket, optionally filtered by properties and broken down by a flag's served value or a property. Requires the product_analytics platform flag and a plan with analytics retention. The range defaults to the last 7 days and is bounded by the plan's analytics retention and AnalyticsQueryMaxDays (GET /insights/events in a company project).
   * @returns InsightEventSeries The event series (GET /insights/events in a company project).
   * @throws ApiError
   */
  public static orgGetProjectInsightEvents({
    organization,
    slug,
    environment,
    event,
    interval = 'day',
    align,
    unit = 'customer',
    includeProperties,
    property,
    propertyValue,
    by,
    where,
    from,
    until,
    cohort,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Event name (GET /insights/events in a company project).
     */
    event: string,
    /**
     * Week starts on Monday in UTC and requires raw event history (GET /insights/events in a company project).
     */
    interval?: 'hour' | 'day' | 'week',
    /**
     * Align day and hour buckets to UTC calendar boundaries (GET /insights/events in a company project).
     */
    align?: 'calendar',
    /**
     * What Units counts (GET /insights/events in a company project).
     */
    unit?: 'customer' | 'subject',
    /**
     * Include property names observed in the raw event range (GET /insights/events in a company project).
     */
    includeProperties?: boolean,
    /**
     * Include independently counted series for up to twenty literal values, prioritizing property_value selections and then frequency for this key. Requires raw event history and cannot be combined with by (GET /insights/events in a company project).
     */
    property?: string,
    /**
     * Literal values to include even when less frequent. Requires property (GET /insights/events in a company project).
     */
    propertyValue?: Array<string>,
    /**
     * Breakdown: flag:KEY or property:KEY (GET /insights/events in a company project).
     */
    by?: string,
    /**
     * Repeatable KEY:VALUE property filter (GET /insights/events in a company project).
     */
    where?: Array<string>,
    /**
     * Range start (RFC 3339) (GET /insights/events in a company project).
     */
    from?: string,
    /**
     * Range end (RFC 3339); defaults to now (GET /insights/events in a company project).
     */
    until?: string,
    /**
     * Key of a live cohort in this environment. Only account units are supported. The series uses its latest successful materialization (GET /insights/events in a company project).
     */
    cohort?: string,
  }): CancelablePromise<InsightEventSeries> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'event': event,
        'interval': interval,
        'align': align,
        'unit': unit,
        'include_properties': includeProperties,
        'property': property,
        'property_value': propertyValue,
        'by': by,
        'where': where,
        'from': from,
        'until': until,
        'cohort': cohort,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Explore event paths after a starting event in a company project.
   * Counts unique accounts and their first three follow-up events within 30 minutes of the first matching starting event. Accounts with incomplete windows are reported separately. Use a shorter lookback for a starting event with over 50000 accounts (POST /insights/paths in a company project).
   * @returns InsightEventPaths Explore event paths after a starting event (POST /insights/paths in a company project).
   * @throws ApiError
   */
  public static orgQueryProjectEventPaths({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightEventPathsRequest,
  }): CancelablePromise<InsightEventPaths> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the accounts in an event path branch in a company project.
   * Use the effective query window returned with the event paths. Counts cover all matching accounts across pages (POST /insights/paths/accounts in a company project).
   * @returns InsightEventPathAccountsPage List the accounts in an event path branch (POST /insights/paths/accounts in a company project).
   * @throws ApiError
   */
  public static orgListProjectEventPathAccounts({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightEventPathAccountsRequest,
  }): CancelablePromise<InsightEventPathAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare event trends for two live cohorts in a company project.
   * Counts events and distinct accounts from the same event snapshot, with one date range and calendar interval for both cohorts. Each cohort counts its members independently (POST /insights/events/compare in a company project).
   * @returns InsightTrendComparison Both series with the cohort membership used for each (POST /insights/events/compare in a company project).
   * @throws ApiError
   */
  public static orgCompareProjectInsightTrendCohorts({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendComparisonRequest,
  }): CancelablePromise<InsightTrendComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/compare',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare trends for two tracked events in a company project.
   * Counts two events and their distinct accounts from one snapshot, with a shared calendar interval and range. An optional live cohort filters both events (POST /insights/events/pair in a company project).
   * @returns InsightTrendComparison The primary and comparison event series with aligned buckets (POST /insights/events/pair in a company project).
   * @throws ApiError
   */
  public static orgCompareProjectInsightTrendEvents({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendEventPairRequest,
  }): CancelablePromise<InsightTrendComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/pair',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare event metrics with the previous complete period in a company project.
   * Compares equal windows of complete UTC days or Monday-start weeks. Both use the same filters and are shortened equally when retained raw history limits the lookback (POST /insights/events/periods in a company project).
   * @returns InsightTrendPeriodComparison The current and previous windows with the series in each (POST /insights/events/periods in a company project).
   * @throws ApiError
   */
  public static orgCompareProjectInsightTrendPeriods({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendPeriodRequest,
  }): CancelablePromise<InsightTrendPeriodComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/periods',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare event metrics before and after a project release in a company project.
   * Compares the full 24 hours on either side of a recorded project activation using identical filters and cohorts. Both windows must be complete and retained (POST /insights/events/release-comparison in a company project).
   * @returns InsightTrendReleaseComparison The recorded activation and the before and after event series (POST /insights/events/release-comparison in a company project).
   * @throws ApiError
   */
  public static orgCompareProjectInsightTrendRelease({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightTrendReleaseRequest,
  }): CancelablePromise<InsightTrendReleaseComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/release-comparison',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List tracked product events for one customer account in a company project.
   * Returns up to 50 events, newest first, within a range clipped to available raw history. Use the cursor with the same account, range and event filter to load older events (GET /insights/accounts/{customer}/activity in a company project).
   * @returns InsightAccountActivityPage Events and their recorded properties (GET /insights/accounts/{customer}/activity in a company project).
   * @throws ApiError
   */
  public static orgGetProjectInsightAccountActivity({
    organization,
    slug,
    environment,
    customer,
    from,
    until,
    event,
    cursor,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Customer account ID for GET /insights/accounts/{customer}/activity in a company project.
     */
    customer: string,
    /**
     * Range start (RFC 3339) for GET /insights/accounts/{customer}/activity in a company project.
     */
    from: string,
    /**
     * Range end (RFC 3339) for GET /insights/accounts/{customer}/activity in a company project.
     */
    until: string,
    /**
     * Exact tracked event name (GET /insights/accounts/{customer}/activity in a company project).
     */
    event?: string,
    /**
     * Cursor returned by the previous page for GET /insights/accounts/{customer}/activity in a company project.
     */
    cursor?: string,
  }): CancelablePromise<InsightAccountActivityPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'customer': customer,
      },
      query: {
        'from': from,
        'until': until,
        'event': event,
        'cursor': cursor,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the accounts behind an event trend period in a company project.
   * Counts matching events and gives their first and last timestamps per account in the exact effective period from the report. Requires raw event history. Each page contains up to 25 accounts in account ID order (POST /insights/events/accounts in a company project).
   * @returns InsightEventAccountsPage Matching account activity and bucket totals (POST /insights/events/accounts in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightEventAccounts({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightEventAccountsRequest,
  }): CancelablePromise<InsightEventAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compute a product analytics funnel in a company project.
   * Read-only. Units that did the steps in order, each step after the previous one, within the window from the first step. A flag breakdown uses the flag value carried by the unit's first-step event. Live cohort funnels use the same range for both cohorts and count completions before the range end (POST /insights/funnel in a company project).
   * @returns InsightFunnel Units and conversion per step, overall and per breakdown value (POST /insights/funnel in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightFunnel({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelRequest,
  }): CancelablePromise<InsightFunnel> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare two periods of funnel entries in a company project.
   * Two adjacent, equally long entry windows. The latest entry window ends one conversion window before the request time, so every entrant has the full time to convert (POST /insights/funnel/periods in a company project).
   * @returns InsightFunnelPeriodComparison Conversion and step timing for the two entry windows (POST /insights/funnel/periods in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightFunnelPeriods({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelPeriodRequest,
  }): CancelablePromise<InsightFunnelPeriodComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/periods',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the customer accounts behind a funnel step in a company project.
   * Uses the same step order, conversion window and event filters as the funnel aggregate. Supply one cohort and its membership timestamp to inspect a live cohort result. Each page contains up to 25 accounts and their matched funnel events. A missing next step can include accounts whose conversion window is still open (POST /insights/funnel/accounts in a company project).
   * @returns InsightFunnelAccountsPage A page of matching customer accounts (POST /insights/funnel/accounts in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightFunnelAccounts({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightFunnelAccountsRequest,
  }): CancelablePromise<InsightFunnelAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Rank first subsequent tracked events after a missed funnel step in a company project.
   * Includes accounts whose conversion window closed by the funnel report end. Uses the report end as the cutoff for subsequent events. The optional accounts_for key returns the accounts behind a ranked path (POST /insights/funnel/drop-off in a company project).
   * @returns InsightFunnelDropOffResult Ranked drop-off paths and an optional page of accounts (POST /insights/funnel/drop-off in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightFunnelDropOff({
    slug,
    environment,
    organization,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: InsightFunnelDropOffRequest,
  }): CancelablePromise<InsightFunnelDropOffResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/drop-off',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List saved account cohorts for the environment in a company project.
   * @returns InsightSavedAccountCohortList Saved account cohorts with their capture metadata (GET /insights/saved-cohorts in a company project).
   * @throws ApiError
   */
  public static orgListProjectInsightSavedAccountCohorts({
    slug,
    environment,
    organization,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<InsightSavedAccountCohortList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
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
      },
    });
  }
  /**
   * Save the accounts in a funnel drop-off path in a company project.
   * Captures the complete account membership in the selected path at save time (POST /insights/saved-cohorts in a company project).
   * @returns InsightSavedAccountCohort Captured cohort (POST /insights/saved-cohorts in a company project).
   * @throws ApiError
   */
  public static orgCreateProjectInsightSavedAccountCohort({
    slug,
    environment,
    organization,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: InsightSavedAccountCohortRequest,
  }): CancelablePromise<InsightSavedAccountCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `A cohort already has this name, the environment is at its cohort limit, or accounts changed during capture (POST /insights/saved-cohorts in a company project).`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Delete a saved account cohort in an organization project.
   * For an organization project. Removes its members, pending follow-up and recovery closeouts, and queued notifications. Dashboard cards that pinned it show it as unavailable.
   * @returns void
   * @throws ApiError
   */
  public static orgDeleteSavedAccountCohort({
    organization,
    slug,
    environment,
    cohortId,
  }: {
    /**
     * Organization slug for the project.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * ID of the organization project saved cohort to delete.
     */
    cohortId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'cohort_id': cohortId,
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
   * Read the return count for a saved retention follow-up cohort in a company project.
   * @returns RetentionFollowUpProgress Follow-up progress or the immutable closeout result when finalized (GET /insights/saved-cohorts/{cohort_id}/retention-follow-up in a company project).
   * @throws ApiError
   */
  public static orgGetRetentionFollowUp({
    organization,
    slug,
    environment,
    cohortId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved cohort ID for GET /insights/saved-cohorts/{cohort_id}/retention-follow-up in a company project.
     */
    cohortId: string,
  }): CancelablePromise<RetentionFollowUpProgress> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}/retention-follow-up',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'cohort_id': cohortId,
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
   * Compute product analytics retention in a company project.
   * Read-only. Cohorts units by the period of their first start event and reports which sent the return event in each following period; only ended periods count. The range defaults to the last 28 days. Two live cohorts use a single range and cutoff (POST /insights/retention in a company project).
   * @returns InsightRetention Overall, per-cohort and per-breakdown retention (POST /insights/retention in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightRetention({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightRetentionRequest,
  }): CancelablePromise<InsightRetention> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare retention for two saved account cohorts in a company project.
   * Reports overall retention for both cohorts using the same effective lookback and completed-period cutoff (POST /insights/retention/compare in a company project).
   * @returns InsightRetentionComparison Overall retention for each saved cohort (POST /insights/retention/compare in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightRetentionComparison({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightRetentionComparisonRequest,
  }): CancelablePromise<InsightRetentionComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention/compare',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the customer accounts behind a retention cell in a company project.
   * Applies the retention report's first-event, grouping and completed-period eligibility rules. Only customer units are supported. Select one cohort and its membership timestamp when inspecting a live cohort result (POST /insights/retention/accounts in a company project).
   * @returns InsightRetentionAccountsPage Counts and a page of accounts for the selected outcome (POST /insights/retention/accounts in a company project).
   * @throws ApiError
   */
  public static orgPostProjectInsightRetentionAccounts({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightRetentionAccountsRequest,
  }): CancelablePromise<InsightRetentionAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read request telemetry by flag value in a company project.
   * Requests, server errors and p95 latency per served value of one flag, from request telemetry and within its retention. The range defaults to the last day (GET /insights/requests in a company project).
   * @returns InsightRequests Request telemetry per flag value (GET /insights/requests in a company project).
   * @throws ApiError
   */
  public static orgGetProjectInsightRequests({
    organization,
    slug,
    environment,
    flag,
    from,
    until,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Flag key (GET /insights/requests in a company project).
     */
    flag: string,
    /**
     * Start of the request telemetry range (RFC 3339); defaults to one day ago (GET /insights/requests in a company project).
     */
    from?: string,
    /**
     * End of the request telemetry range (RFC 3339); defaults to now (GET /insights/requests in a company project).
     */
    until?: string,
  }): CancelablePromise<InsightRequests> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/requests',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'flag': flag,
        'from': from,
        'until': until,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read the production funnel release monitor in a company project.
   * The monitor is null when disabled (GET /insights/funnel-release-monitor in a company project).
   * @returns FunnelReleaseMonitorResponse The production monitor settings (GET /insights/funnel-release-monitor in a company project).
   * @throws ApiError
   */
  public static orgGetFunnelReleaseMonitor({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<FunnelReleaseMonitorResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Configure the production funnel release monitor in a company project.
   * Configure one saved funnel and one notification channel. New releases or deploys are checked after one full entry day and conversion window (PUT /insights/funnel-release-monitor in a company project).
   * @returns FunnelReleaseMonitorResponse The production monitor settings (PUT /insights/funnel-release-monitor in a company project).
   * @throws ApiError
   */
  public static orgPutFunnelReleaseMonitor({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: FunnelReleaseMonitorSettings,
  }): CancelablePromise<FunnelReleaseMonitorResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Disable production funnel release monitoring in a company project.
   * Saved release reviews are retained (DELETE /insights/funnel-release-monitor in a company project).
   * @returns void
   * @throws ApiError
   */
  public static orgDeleteFunnelReleaseMonitor({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * List the 50 most recent product analytics release reviews in a company project.
   * @returns AnalyticsReleaseReviewList Review summaries in newest-first order (GET /insights/release-reviews in a company project).
   * @throws ApiError
   */
  public static orgListFunnelReleaseReviews({
    slug,
    environment,
    organization,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<AnalyticsReleaseReviewList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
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
      },
    });
  }
  /**
   * Capture a saved funnel or week-one account retention for a flag rollout in a company project.
   * Requires deploy-write access and MFA when configured. Funnel reviews use the current flag publication and request telemetry. Retention reviews can use older publications and attribute accounts to the flag recorded on their first event. Week-one return windows close as of the capture time (POST /insights/release-reviews in a company project).
   * @returns AnalyticsReleaseReview The immutable review snapshot (POST /insights/release-reviews in a company project).
   * @throws ApiError
   */
  public static orgCreateFunnelReleaseReview({
    slug,
    environment,
    organization,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: AnalyticsReleaseReviewRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read a saved product analytics release review in a company project.
   * @returns AnalyticsReleaseReview The captured window, report definition and aggregate evidence (GET /insights/release-reviews/{review} in a company project).
   * @throws ApiError
   */
  public static orgGetFunnelReleaseReview({
    slug,
    environment,
    organization,
    review,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Release review ID for /insights/release-reviews/{review} in a company project.
     */
    review: string,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
        'review': review,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare the next events of accounts that dropped off around a release in a company project.
   * Uses the saved review’s entry periods, steps, and optional segment. Looks for the first event within each account’s full conversion window and uses one set of top events across both periods (POST /insights/release-reviews/{review}/funnel/drop-off in a company project).
   * @returns ReleaseFunnelDropOffComparison Before- and after-release drop-off paths (POST /insights/release-reviews/{review}/funnel/drop-off in a company project).
   * @throws ApiError
   */
  public static orgCompareReleaseFunnelDropOff({
    organization,
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/funnel/drop-off in a company project.
     */
    review: string,
    requestBody: ReleaseFunnelDropOffRequest,
  }): CancelablePromise<ReleaseFunnelDropOffComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List accounts in one drop-off path from a release review in a company project.
   * Uses the same captured entry period and conversion windows as the comparison (POST /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project).
   * @returns InsightFunnelAccountsPage The path accounts in the selected period (POST /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project).
   * @throws ApiError
   */
  public static orgListReleaseFunnelDropOffAccounts({
    organization,
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project.
     */
    review: string,
    requestBody: ReleaseFunnelDropOffAccountsRequest,
  }): CancelablePromise<InsightFunnelAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List recovery reports attached to a saved release review in a company project.
   * @returns ReleaseRecoveryList Release recovery data (GET /insights/release-reviews/{review}/recoveries in a company project).
   * @throws ApiError
   */
  public static orgListReleaseRecoveries({
    organization,
    slug,
    environment,
    review,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries in a company project.
     */
    review: string,
  }): CancelablePromise<ReleaseRecoveryList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Capture an after-release drop-off path as a fixed recovery cohort in a company project.
   * @returns ReleaseRecovery Release recovery data (POST /insights/release-reviews/{review}/recoveries in a company project).
   * @throws ApiError
   */
  public static orgCreateReleaseRecovery({
    organization,
    slug,
    environment,
    review,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/recoveries in a company project.
     */
    review: string,
    requestBody: CreateReleaseRecoveryRequest,
  }): CancelablePromise<ReleaseRecovery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read the same cohort’s recovery within seven days after the selected fix in a company project.
   * @returns ReleaseRecoveryDetail Release recovery data (GET /insights/release-reviews/{review}/recoveries/{recovery} in a company project).
   * @throws ApiError
   */
  public static orgGetReleaseRecovery({
    organization,
    slug,
    environment,
    review,
    recovery,
    validationActivationId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery} in a company project.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery} in a company project.
     */
    recovery: string,
    /**
     * Preview validation windows for this fix activation. Returns validation setup without computing recovery progress (GET /insights/release-reviews/{review}/recoveries/{recovery} in a company project).
     */
    validationActivationId?: string,
  }): CancelablePromise<ReleaseRecoveryDetail> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'validation_activation_id': validationActivationId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List accounts for one outcome of a saved release recovery report in a company project.
   * @returns ReleaseRecoveryAccountsPage A page of accounts and their first matching completion when recovered (GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project).
   * @throws ApiError
   */
  public static orgListReleaseRecoveryAccounts({
    organization,
    slug,
    environment,
    review,
    recovery,
    activationId,
    observedUntil,
    outcome,
    after,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project.
     */
    recovery: string,
    /**
     * Fix activation on the recovery report (GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project).
     */
    activationId: string,
    /**
     * Observation cutoff from the recovery report. Reuse it across pages (GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project).
     */
    observedUntil: string,
    /**
     * Which validation accounts to list, recovered or remaining for GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project.
     */
    outcome: 'recovered' | 'remaining',
    /**
     * Cursor from the previous page (GET /insights/release-reviews/{review}/recoveries/{recovery}/accounts in a company project).
     */
    after?: string,
  }): CancelablePromise<ReleaseRecoveryAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'observed_until': observedUntil,
        'outcome': outcome,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Select the fix release that starts the recovery window in a company project.
   * @returns ReleaseRecovery Release recovery data (PUT /insights/release-reviews/{review}/recoveries/{recovery}/fix in a company project).
   * @throws ApiError
   */
  public static orgSetReleaseRecoveryFix({
    organization,
    slug,
    environment,
    review,
    recovery,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/fix in a company project.
     */
    review: string,
    /**
     * Release recovery ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/fix in a company project.
     */
    recovery: string,
    requestBody: SetReleaseRecoveryFixRequest,
  }): CancelablePromise<ReleaseRecovery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save a comparison of the original drop-off path around the selected fix in a company project.
   * Compares the configured number of full entry days on each side of the fix, after both conversion windows close. Excludes the fixed recovery cohort. Returns the same saved result for repeated requests for that fix (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a company project).
   * @returns ReleaseRecoveryValidation Saved fix validation result (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a company project).
   * @returns FunnelReleaseComparisonPending The full conversion window for post-fix entrants is still open (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a company project).
   * @throws ApiError
   */
  public static orgValidateReleaseRecoveryFix({
    organization,
    slug,
    environment,
    review,
    recovery,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a company project.
     */
    review: string,
    /**
     * Release recovery ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a company project.
     */
    recovery: string,
    requestBody: CreateReleaseRecoveryValidationRequest,
  }): CancelablePromise<ReleaseRecoveryValidation | FunnelReleaseComparisonPending> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List post-fix drop-off accounts for a segment in a saved comparison in a company project.
   * Replays the saved post-fix window and segment. Returns accounts when retained activity reproduces the saved path count (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project).
   * @returns InsightFunnelAccountsPage Post-fix accounts that followed the measured drop-off path in this segment (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project).
   * @throws ApiError
   */
  public static orgListReleaseRecoveryValidationAccounts({
    organization,
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    after,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project.
     */
    recovery: string,
    /**
     * Fix activation on the saved comparison (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project).
     */
    activationId: string,
    /**
     * Zero-based index in the saved segment rows (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project).
     */
    segmentIndex: number,
    /**
     * Cursor from the previous page (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts in a company project).
     */
    after?: string,
  }): CancelablePromise<InsightFunnelAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Compare how often affected accounts return before and after a fix in a company project.
   * Uses the saved post-fix entry window and an equally long earlier entry window for the selected segment. The earlier window gives each baseline account time to complete conversion and follow-up before activation. Both sides use the saved missed step and the same follow-up length (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project).
   * @returns ReleaseRecoveryValidationRetention Return counts, eligibility, and overlap for the two saved groups (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project).
   * @throws ApiError
   */
  public static orgCompareReleaseRecoveryValidationRetention({
    organization,
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
    after,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project.
     */
    recovery: string,
    /**
     * Fix activation ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project.
     */
    followUpDays: 1 | 3 | 7,
    /**
     * Cursor for the next page of overlapping accounts (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention in a company project).
     */
    after?: string,
  }): CancelablePromise<ReleaseRecoveryValidationRetention> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Schedule a fix retention snapshot in a company project.
   * Saves one immutable comparison with a fully pre-fix baseline when follow-up is complete. An optional target is fixed when the capture is scheduled. Repeating the request returns the existing capture, including any previously saved comparison (PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project).
   * @returns ReleaseRetentionCapture The scheduled, saved, or unavailable capture (PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project).
   * @throws ApiError
   */
  public static orgScheduleReleaseRecoveryRetention({
    organization,
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project.
     */
    review: string,
    /**
     * Release recovery ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project.
     */
    recovery: string,
    /**
     * Fix activation ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule in a company project.
     */
    followUpDays: 1 | 3 | 7,
    requestBody?: {
      target?: ReleaseRetentionTarget;
    },
  }): CancelablePromise<ReleaseRetentionCapture> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read one saved fix retention comparison in a company project.
   * Returns the original aggregate capture independently of retained events (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).
   * @returns ReleaseRecoveryRetentionSnapshot The saved aggregate comparison (GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).
   * @throws ApiError
   */
  public static orgGetReleaseRecoveryRetentionSnapshot({
    organization,
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    review: string,
    /**
     * Release recovery ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    recovery: string,
    /**
     * Fix activation ID for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for GET /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    followUpDays: 1 | 3 | 7,
  }): CancelablePromise<ReleaseRecoveryRetentionSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Save the completed fix retention comparison in a company project.
   * Keeps the first aggregate capture for this activation, segment and duration. The comparison must match the live result and have completed follow-up (PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).
   * @returns ReleaseRecoveryRetentionSnapshot The saved aggregate comparison (PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project).
   * @throws ApiError
   */
  public static orgSaveReleaseRecoveryRetentionSnapshot({
    organization,
    slug,
    environment,
    review,
    recovery,
    activationId,
    segmentIndex,
    followUpDays,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    review: string,
    /**
     * Release recovery ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    recovery: string,
    /**
     * Fix activation ID for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    activationId: string,
    /**
     * Zero-based index of the saved segment row for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    segmentIndex: number,
    /**
     * Follow-up window in days for PUT /insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot in a company project.
     */
    followUpDays: 1 | 3 | 7,
    requestBody: SaveReleaseRecoveryRetentionSnapshotRequest,
  }): CancelablePromise<ReleaseRecoveryRetentionSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      query: {
        'activation_id': activationId,
        'segment_index': segmentIndex,
        'follow_up_days': followUpDays,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the post-fix affected accounts in a segment as a cohort in a company project.
   * Captures the full matching group after checking that retained events reproduce the saved count. The snapshot records its source comparison and can be used in Retention (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project).
   * @returns InsightSavedAccountCohort Saved account cohort (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project).
   * @throws ApiError
   */
  public static orgCreateReleaseRecoveryValidationCohort({
    organization,
    slug,
    environment,
    review,
    recovery,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Release review ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project.
     */
    review: string,
    /**
     * Release recovery ID for POST /insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project.
     */
    recovery: string,
    requestBody: CreateReleaseRecoveryValidationCohortRequest,
  }): CancelablePromise<InsightSavedAccountCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'review': review,
        'recovery': recovery,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List returned or missed accounts for a saved retention review variant in a company project.
   * Uses the review's saved cohort enrollment window, flag attribution and observation cutoff. Account details use events still available in the project environment (POST /insights/release-reviews/{review}/retention/accounts in a company project).
   * @returns InsightRetentionAccountsPage A page of accounts matching the requested week-one outcome (POST /insights/release-reviews/{review}/retention/accounts in a company project).
   * @throws ApiError
   */
  public static orgPostRetentionReleaseAccounts({
    slug,
    environment,
    organization,
    review,
    requestBody,
  }: {
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Release review ID for /insights/release-reviews/{review}/retention/accounts in a company project.
     */
    review: string,
    requestBody: RetentionReleaseAccountsRequest,
  }): CancelablePromise<InsightRetentionAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts',
      path: {
        'slug': slug,
        'environment': environment,
        'organization': organization,
        'review': review,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List dashboards in this environment in a company project.
   * @returns AnalyticsDashboardList List dashboards in this environment (GET /insights/dashboards in a company project).
   * @throws ApiError
   */
  public static orgListProjectAnalyticsDashboards({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<AnalyticsDashboardList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Create a named dashboard in a company project.
   * @returns AnalyticsDashboard Create a named dashboard (POST /insights/dashboards in a company project).
   * @throws ApiError
   */
  public static orgCreateProjectAnalyticsDashboard({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: AnalyticsDashboardCreateRequest,
  }): CancelablePromise<AnalyticsDashboard> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Replace the dashboard’s ordered report list or rename it in a company project.
   * @returns AnalyticsDashboard Replace the dashboard’s ordered report list (PUT /insights/dashboards/{dashboard} in a company project).
   * @throws ApiError
   */
  public static orgUpdateProjectAnalyticsDashboard({
    organization,
    slug,
    environment,
    dashboard,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Analytics dashboard ID for PUT /insights/dashboards/{dashboard} in a company project.
     */
    dashboard: string,
    requestBody: AnalyticsDashboardUpdateRequest,
  }): CancelablePromise<AnalyticsDashboard> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'dashboard': dashboard,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Delete an organization project dashboard.
   * Deletes a dashboard in an organization project. Its pinned reports and saved cohorts are kept.
   * @returns void
   * @throws ApiError
   */
  public static orgDeleteProjectAnalyticsDashboard({
    organization,
    slug,
    environment,
    dashboard,
  }: {
    /**
     * Organization that owns the project.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * ID of the organization project dashboard to delete.
     */
    dashboard: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'dashboard': dashboard,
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
   * List the available notification channels for saved insights in a company project.
   * Requires permission to edit the project's saved insights. Returns display names and IDs for channels in the account namespace that owns the report (GET /insights/notification-channels in a company project).
   * @returns SavedInsightChannel Available notification channels (GET /insights/notification-channels in a company project).
   * @throws ApiError
   */
  public static orgListSavedInsightChannels({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<Array<SavedInsightChannel>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/notification-channels',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * List the environment's saved insights in a company project.
   * Saved insights with their query, schedule, last scheduled value and alert state. Anyone who can read the project lists them. Requires the saved_insights and product_analytics platform flags (GET /insights/saved in a company project).
   * @returns SavedInsightList The environment's saved insights (GET /insights/saved in a company project).
   * @throws ApiError
   */
  public static orgListProjectSavedInsights({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<SavedInsightList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Save an insight in a company project.
   * Saves an events, funnel or retention query over the last range_days days, with an optional daily or weekly digest and threshold alert sent to the account's notification channels. At most 50 per environment (409 saved_insight_limit) (POST /insights/saved in a company project).
   * @returns SavedInsight The created saved insight (POST /insights/saved in a company project).
   * @throws ApiError
   */
  public static orgCreateProjectSavedInsight({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: SavedInsightRequest,
  }): CancelablePromise<SavedInsight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Replace a saved insight in a company project.
   * Replaces the query and schedule. Changing the query, range or alert resets the alert state to ok (PUT /insights/saved/{key} in a company project).
   * @returns SavedInsight The replaced saved insight (PUT /insights/saved/{key} in a company project).
   * @throws ApiError
   */
  public static orgReplaceProjectSavedInsight({
    organization,
    slug,
    environment,
    key,
    requestBody,
    expectedUpdatedAt,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the saved insight to replace (PUT /insights/saved/{key} in a company project).
     */
    key: string,
    requestBody: SavedInsightRequest,
    /**
     * Only replace the report if its updated_at still matches (PUT /insights/saved/{key} in a company project).
     */
    expectedUpdatedAt?: string,
  }): CancelablePromise<SavedInsight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'expected_updated_at': expectedUpdatedAt,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List a saved funnel’s regression alert transitions, most recent first in a company project.
   * @returns FunnelAlertHistoryPage A page of funnel regression alert transitions (GET /insights/saved/{key}/alert-history in a company project).
   * @throws ApiError
   */
  public static orgListSavedFunnelAlerts({
    organization,
    slug,
    environment,
    key,
    before,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/alert-history in a company project).
     */
    key: string,
    /**
     * Cursor returned by the previous page (GET /insights/saved/{key}/alert-history in a company project).
     */
    before?: string,
  }): CancelablePromise<FunnelAlertHistoryPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'before': before,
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
   * Read the saved comparison that triggered a retention regression alert in a company project.
   * @returns RetentionAlertSnapshot The saved comparison and evaluated alert rule (GET /insights/saved/{key}/retention-alert-history/{alert_id} in a company project).
   * @throws ApiError
   */
  public static orgGetSavedRetentionAlert({
    organization,
    slug,
    environment,
    key,
    alertId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved retention report key (GET /insights/saved/{key}/retention-alert-history/{alert_id} in a company project).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/retention-alert-history/{alert_id} in a company project.
     */
    alertId: string,
  }): CancelablePromise<RetentionAlertSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * List the accounts saved as missed for a segment of the latest retention alert cohort in a company project.
   * @returns RetentionAlertAccountsPage A page of the accounts saved as missed when the breach fired (GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts in a company project).
   * @throws ApiError
   */
  public static orgGetSavedRetentionAlertAccounts({
    organization,
    slug,
    environment,
    key,
    alertId,
    segment,
    after,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved retention report key (GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts in a company project).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts in a company project.
     */
    alertId: string,
    /**
     * Zero-based row index in the saved segment breakdown (GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts in a company project).
     */
    segment: number,
    /**
     * Cursor returned by the previous page (GET /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts in a company project).
     */
    after?: string,
  }): CancelablePromise<RetentionAlertAccountsPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'segment': segment,
      },
      query: {
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Save a retention alert segment's missed accounts as a follow-up cohort in a company project.
   * @returns InsightSavedAccountCohort Captured cohort and its retention alert source (POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort in a company project).
   * @throws ApiError
   */
  public static orgSaveRetentionFollowUpCohort({
    organization,
    slug,
    environment,
    key,
    alertId,
    segment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved report key for POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort in a company project.
     */
    key: string,
    /**
     * Alert snapshot ID for POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort in a company project.
     */
    alertId: string,
    /**
     * Zero-based row index in the saved segment breakdown (POST /insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort in a company project).
     */
    segment: number,
    requestBody: SaveRetentionFollowUpRequest,
  }): CancelablePromise<InsightSavedAccountCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'segment': segment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Read the saved comparison for a funnel alert transition in a company project.
   * @returns FunnelAlertSnapshot The comparison as evaluated (GET /insights/saved/{key}/alert-history/{alert_id} in a company project).
   * @throws ApiError
   */
  public static orgGetSavedFunnelAlert({
    organization,
    slug,
    environment,
    key,
    alertId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/alert-history/{alert_id} in a company project).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/alert-history/{alert_id} in a company project.
     */
    alertId: string,
  }): CancelablePromise<FunnelAlertSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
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
   * Compare the saved funnel before and after a captured release in a company project.
   * Equal entry periods have fully observed conversion windows. The before cohort finishes converting before the release. Reports the latest other release within the observation interval (GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
   * @returns FunnelReleaseComparisonPreview The before-and-after funnel and any overlapping release (GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
   * @throws ApiError
   */
  public static orgCompareSavedFunnelAlertRelease({
    organization,
    slug,
    environment,
    key,
    alertId,
    activation,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
     */
    key: string,
    /**
     * Alert snapshot ID for GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project.
     */
    alertId: string,
    /**
     * Release activation ID captured with the alert (GET /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
     */
    activation: string,
  }): CancelablePromise<FunnelReleaseComparisonPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'activation': activation,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the displayed funnel release comparison to Release reviews in a company project.
   * Stores the signed comparison exactly as shown. Submitting the same capture returns the existing review (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
   * @returns AnalyticsReleaseReview The existing saved comparison (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
   * @throws ApiError
   */
  public static orgSaveFunnelAlertReleaseComparison({
    organization,
    slug,
    environment,
    key,
    alertId,
    activation,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
     */
    key: string,
    /**
     * Alert snapshot ID for POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project.
     */
    alertId: string,
    /**
     * Release activation ID captured with the alert (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a company project).
     */
    activation: string,
    requestBody: SaveFunnelReleaseComparisonRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'alert_id': alertId,
        'activation': activation,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Compare the saved funnel before and after a release in the environment in a company project.
   * Uses equal entry periods with full conversion windows, the saved steps and primary cohort, and an optional entry property. Reports the latest other release within the observation interval (GET /insights/saved/{key}/release-comparison/{activation} in a company project).
   * @returns SavedFunnelReleaseComparisonPreview The before-and-after funnel and any overlapping release (GET /insights/saved/{key}/release-comparison/{activation} in a company project).
   * @returns FunnelReleaseComparisonPending The first full after-release entry day still has time to convert (GET /insights/saved/{key}/release-comparison/{activation} in a company project).
   * @throws ApiError
   */
  public static orgCompareSavedFunnelRelease({
    organization,
    slug,
    environment,
    key,
    activation,
    segmentProperty,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/release-comparison/{activation} in a company project).
     */
    key: string,
    /**
     * Release activation ID in this environment (GET /insights/saved/{key}/release-comparison/{activation} in a company project).
     */
    activation: string,
    /**
     * Optional property on the matched entry event (GET /insights/saved/{key}/release-comparison/{activation} in a company project).
     */
    segmentProperty?: string,
  }): CancelablePromise<SavedFunnelReleaseComparisonPreview | FunnelReleaseComparisonPending> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'activation': activation,
      },
      query: {
        'segment_property': segmentProperty,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the displayed funnel release comparison to Release reviews in a company project in a company project.
   * Stores the signed comparison exactly as shown. Submitting the same capture returns the existing review (POST /insights/saved/{key}/release-comparison/{activation} in a company project).
   * @returns AnalyticsReleaseReview The existing saved comparison (POST /insights/saved/{key}/release-comparison/{activation} in a company project).
   * @throws ApiError
   */
  public static orgSaveSavedFunnelReleaseComparison({
    organization,
    slug,
    environment,
    key,
    activation,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (POST /insights/saved/{key}/release-comparison/{activation} in a company project).
     */
    key: string,
    /**
     * Release activation ID in this environment (POST /insights/saved/{key}/release-comparison/{activation} in a company project).
     */
    activation: string,
    requestBody: SaveFunnelReleaseComparisonRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'activation': activation,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * List recent deploys in the environment that a saved funnel can be compared around in a company project.
   * The newest 50 deploys within the plan's event retention. Each entry is the moment one deployment of an app took all traffic from a different one, so an app's first deploy and a canary that was given up are absent. Requires the funnel_deployment_comparison platform flag in a company project.
   * @returns DeploymentTrafficChangeList Recent deploys, newest first in a company project.
   * @throws ApiError
   */
  public static orgListDeploymentTrafficChanges({
    organization,
    slug,
    environment,
    app,
    deployment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Only deploys of this app (slug) in a company project.
     */
    app?: string,
    /**
     * Only the entries of this deployment ID in a company project.
     */
    deployment?: string,
  }): CancelablePromise<DeploymentTrafficChangeList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/deployment-changes',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'app': app,
        'deployment': deployment,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Compare the saved funnel before and after a deploy in a company project.
   * Uses equal entry periods with full conversion windows. After a canary, entrants from the shared-traffic period count on neither side. Names other deploys in the project, and the latest project release, within the observed periods, because either could explain a change in a company project.
   * @returns FunnelDeploymentComparisonPreview The before-and-after funnel and any overlapping deploys in a company project.
   * @returns FunnelReleaseComparisonPending The first full entry day after the deploy still has time to convert in a company project.
   * @throws ApiError
   */
  public static orgCompareFunnelDeployment({
    organization,
    slug,
    environment,
    key,
    change,
    segmentProperty,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (GET /insights/saved/{key}/deployment-comparison/{change} in a company project).
     */
    key: string,
    /**
     * Deploy ID from GET /insights/deployment-changes (GET /insights/saved/{key}/deployment-comparison/{change} in a company project).
     */
    change: string,
    /**
     * Optional property on the matched entry event (GET /insights/saved/{key}/deployment-comparison/{change} in a company project).
     */
    segmentProperty?: string,
  }): CancelablePromise<FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'change': change,
      },
      query: {
        'segment_property': segmentProperty,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Save the displayed deploy comparison to Release reviews in a company project.
   * Stores the signed comparison exactly as shown. Submitting the same capture returns the existing review (POST /insights/saved/{key}/deployment-comparison/{change} in a company project).
   * @returns AnalyticsReleaseReview The existing saved comparison (POST /insights/saved/{key}/deployment-comparison/{change} in a company project).
   * @throws ApiError
   */
  public static orgSaveFunnelDeploymentComparison({
    organization,
    slug,
    environment,
    key,
    change,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Saved funnel key (POST /insights/saved/{key}/deployment-comparison/{change} in a company project).
     */
    key: string,
    /**
     * Deploy ID from GET /insights/deployment-changes (POST /insights/saved/{key}/deployment-comparison/{change} in a company project).
     */
    change: string,
    requestBody: SaveFunnelReleaseComparisonRequest,
  }): CancelablePromise<AnalyticsReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
        'change': change,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Run a saved insight now in a company project.
   * Read-only. Runs the saved query over its last range_days days, clamped to the plan's analytics retention, and returns its value and result. format=csv returns a CSV attachment instead: one row per series point, funnel step or retention period (GET /insights/saved/{key}/run in a company project).
   * @returns SavedInsightResult The saved insight's value and result (GET /insights/saved/{key}/run in a company project).
   * @throws ApiError
   */
  public static orgRunProjectSavedInsight({
    organization,
    slug,
    environment,
    key,
    format,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the saved insight to run (GET /insights/saved/{key}/run in a company project).
     */
    key: string,
    /**
     * json (default) or csv (GET /insights/saved/{key}/run in a company project).
     */
    format?: 'json' | 'csv',
  }): CancelablePromise<SavedInsightResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/run',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      query: {
        'format': format,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * List the environment's cohorts in a company project.
   * Saved cohorts with their definition, member count, the plan's member bound and the last refresh. Flag rules target a cohort with the gregale.cohort attribute. Requires product analytics (GET /cohorts in a company project).
   * @returns InsightCohortList The environment's cohorts (GET /cohorts in a company project).
   * @throws ApiError
   */
  public static orgListProjectInsightCohorts({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
  }): CancelablePromise<InsightCohortList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Save a cohort in a company project.
   * Members are computed within a minute, then hourly. Events sent with a browser key do not count. At most 20 cohorts per environment (409 analytics_cohort_limit); members per cohort are bounded by plan (Hobby 1,000, Pro 10,000, Scale 100,000) (POST /cohorts in a company project).
   * @returns InsightCohort The saved cohort, before its first refresh (POST /cohorts in a company project).
   * @throws ApiError
   */
  public static orgCreateProjectInsightCohort({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    requestBody: InsightCohortRequest,
  }): CancelablePromise<InsightCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Recompute a cohort now in a company project.
   * Asks for the cohort's members to be recomputed on the next reconciler pass instead of at the hourly refresh (POST /cohorts/{key}/refresh in a company project).
   * @returns InsightCohort The refresh is requested (POST /cohorts/{key}/refresh in a company project).
   * @throws ApiError
   */
  public static orgRefreshProjectInsightCohort({
    organization,
    slug,
    environment,
    key,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Key of the cohort to recompute (POST /cohorts/{key}/refresh in a company project).
     */
    key: string,
  }): CancelablePromise<InsightCohort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts/{key}/refresh',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'key': key,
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
   * List up to 100 immutable configuration versions in a company project.
   * Returns publication audit metadata in descending order; use before_version to continue history (GET /flags/versions in a company project).
   * @returns FeatureFlagVersion Configuration history in descending version order (GET /flags/versions in a company project).
   * @throws ApiError
   */
  public static orgListProjectFlagVersions({
    organization,
    slug,
    environment,
    beforeVersion,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Exclusive version boundary for older history pages (GET /flags/versions in a company project).
     */
    beforeVersion?: number,
  }): CancelablePromise<Array<FeatureFlagVersion>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/flags/versions',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'before_version': beforeVersion,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read current or historical feature flag configuration in a company project.
   * Requires operator enablement via FAAS_FLAGS_ENABLED. Account-scoped read credentials only; app deploy tokens cannot read project-wide targeting lists (GET /flags in a company project).
   * @returns FeatureFlagVersion Current or selected historical configuration publication (GET /flags in a company project).
   * @throws ApiError
   */
  public static orgGetProjectFlags({
    organization,
    slug,
    environment,
    version,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project that owns this environment flag configuration.
     */
    slug: string,
    /**
     * Named environment whose flag configuration is selected.
     */
    environment: string,
    /**
     * Historical version; omit for current (GET /flags in a company project).
     */
    version?: number,
  }): CancelablePromise<FeatureFlagVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/flags',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'version': version,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
}
