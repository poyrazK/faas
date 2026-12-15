/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionBackupBlocker } from './ProjectPromotionBackupBlocker.js';
import type { ProjectPromotionBackupPolicy } from './ProjectPromotionBackupPolicy.js';
/**
 * Refused promotion admission with optional authorized database details.
 */
export type ProjectPromotionBackupGate = {
  policy: ProjectPromotionBackupPolicy;
  status: 'blocked' | 'unavailable';
  blockers?: Array<ProjectPromotionBackupBlocker>;
};

