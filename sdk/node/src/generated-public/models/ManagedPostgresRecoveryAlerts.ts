/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAlert } from './ManagedPostgresRecoveryAlert.js';
import type { ManagedPostgresRecoveryAlertPolicy } from './ManagedPostgresRecoveryAlertPolicy.js';
export type ManagedPostgresRecoveryAlerts = {
  database_id: string;
  policy?: ManagedPostgresRecoveryAlertPolicy;
  alerts: Array<ManagedPostgresRecoveryAlert>;
};

