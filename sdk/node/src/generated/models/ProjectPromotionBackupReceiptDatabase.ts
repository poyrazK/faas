/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupVerification } from './ManagedPostgresBackupVerification.js';
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
export type ProjectPromotionBackupReceiptDatabase = {
  verification: ManagedPostgresBackupVerification;
  bindings: Array<ProjectPromotionRecoveryBinding>;
  action?: ManagedPostgresRecoveryAction;
};

