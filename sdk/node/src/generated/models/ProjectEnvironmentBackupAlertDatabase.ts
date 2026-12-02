/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
export type ProjectEnvironmentBackupAlertDatabase = {
  database_id: string;
  archive_id: string;
  run_id: string;
  fresh_until: string;
  bindings: Array<ProjectPromotionRecoveryBinding>;
  action: ManagedPostgresRecoveryAction;
};

