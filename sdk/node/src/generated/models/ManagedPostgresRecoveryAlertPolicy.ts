/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Evidence requirements, freshness, schedule-blocker and portable backup thresholds for recovery alerts.
 */
export type ManagedPostgresRecoveryAlertPolicy = {
  max_age_seconds: number;
  blocked_after_seconds: number;
  /**
   * Set 60 to 86400 seconds to opt in to portable backup alerts. Set 0 to disable or omit to preserve the setting.
   */
  backup_grace_seconds?: number;
  /**
   * Require passing row checks from the current drill schedule. Omit to preserve the setting. Set false to use general drill evidence.
   */
  require_scheduled_checks?: boolean;
};

