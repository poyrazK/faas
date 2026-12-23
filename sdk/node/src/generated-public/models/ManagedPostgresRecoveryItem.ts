/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAlert } from './ManagedPostgresRecoveryAlert.js';
import type { ManagedPostgresRecoveryAlertPolicy } from './ManagedPostgresRecoveryAlertPolicy.js';
import type { ManagedPostgresRecoveryBackup } from './ManagedPostgresRecoveryBackup.js';
import type { ManagedPostgresRecoverySchedule } from './ManagedPostgresRecoverySchedule.js';
import type { ManagedPostgresRestoreDrillCheck } from './ManagedPostgresRestoreDrillCheck.js';
/**
 * A database recovery verdict with drill evidence, alerts and portable backup status.
 */
export type ManagedPostgresRecoveryItem = {
  database_id: string;
  name: string;
  database_state: string;
  needs_attention: boolean;
  status: 'passed' | 'missing' | 'stale' | 'pending' | 'failed' | 'unavailable' | 'blocked' | 'not_applicable';
  code: string;
  next_action: string;
  evidence?: ManagedPostgresRestoreDrillCheck;
  /**
   * Current scheduled row-check evidence used for the verdict when required by the alert policy. Its age limit is the smaller of the requested age and the policy limit.
   */
  scheduled_evidence?: ManagedPostgresRestoreDrillCheck;
  /**
   * End of the grace period for an active schedule revision awaiting its first result.
   */
  scheduled_grace_until?: string;
  portable_backup?: ManagedPostgresRecoveryBackup;
  schedule?: ManagedPostgresRecoverySchedule;
  alert_policy?: ManagedPostgresRecoveryAlertPolicy;
  alerts?: Array<ManagedPostgresRecoveryAlert>;
};

