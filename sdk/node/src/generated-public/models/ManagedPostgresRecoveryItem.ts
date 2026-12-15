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
  portable_backup?: ManagedPostgresRecoveryBackup;
  schedule?: ManagedPostgresRecoverySchedule;
  alert_policy?: ManagedPostgresRecoveryAlertPolicy;
  alerts?: Array<ManagedPostgresRecoveryAlert>;
};

