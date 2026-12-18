/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentCronActivationStatus } from './DeploymentCronActivationStatus.js';
/**
 * Cron activation and pending self-managed Postgres Changes for this deployment. CLI-owned settings are additionally reflected in CLI receipts.
 */
export type DeploymentConfigurationStatus = {
  /**
   * True when no deferred cron activation is recorded or the tracked intent was activated.
   */
  complete: boolean;
  crons: DeploymentCronActivationStatus;
  /**
   * Pending activation or local installation of a self-managed Postgres Changes feed for this deployment. Omitted when no setup remains pending.
   */
  postgres_changes?: 'pending' | 'pending_install';
};

