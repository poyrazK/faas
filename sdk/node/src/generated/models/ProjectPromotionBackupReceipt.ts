/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionBackupPolicy } from './ProjectPromotionBackupPolicy.js';
import type { ProjectPromotionBackupReceiptDatabase } from './ProjectPromotionBackupReceiptDatabase.js';
/**
 * Recorded portable backup evidence from promotion admission. Visible with PostgreSQL read access.
 */
export type ProjectPromotionBackupReceipt = {
  environment_id: string;
  policy: ProjectPromotionBackupPolicy;
  status: 'ready' | 'not_applicable';
  evaluated_at: string;
  databases: Array<ProjectPromotionBackupReceiptDatabase>;
};

