/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAlert } from './ManagedPostgresRecoveryAlert.js';
import type { ManagedPostgresRecoveryAlertPolicy } from './ManagedPostgresRecoveryAlertPolicy.js';
/**
 * The database recovery alert policy and retained alert history.
 */
export type ManagedPostgresRecoveryAlerts = {
  database_id: string;
  policy?: ManagedPostgresRecoveryAlertPolicy;
  alerts: Array<ManagedPostgresRecoveryAlert>;
};

