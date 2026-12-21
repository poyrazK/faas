/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
import type { ProjectEnvironmentBackupFollowUp } from './ProjectEnvironmentBackupFollowUp.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
/**
 * A read-only follow-up for an environment backup finding.
 */
export type ProjectEnvironmentBackupNextStep = {
  kind: 'wait_for_automatic_verification' | 'wait_for_verification' | 'wait_for_cleanup' | 'verify_current_archive' | 'refresh_delivery' | 'inspect_verification_failure' | 'inspect_delivery' | 'inspect_backup_evidence';
  reason_code: string;
  instruction: string;
  retry_when: 'saved_policy_ready' | 'explicit_check_ready';
  database_id: string;
  archive_id?: string;
  run_id?: string;
  failure_code?: string;
  bindings: Array<ProjectPromotionRecoveryBinding>;
  action: ManagedPostgresRecoveryAction;
  follow_up?: ProjectEnvironmentBackupFollowUp;
};

