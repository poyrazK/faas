/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionRecoveryDatabase } from './ProjectPromotionRecoveryDatabase.js';
/**
 * Advisory recovery evidence for destination PostgreSQL bindings. The promotion identity and admission use their own checks.
 */
export type ProjectPromotionPostgresRecovery = {
  environment: string;
  evaluated_at: string;
  max_age_seconds: number;
  /**
   * Requested portable backup capture age limit when portable backup evidence is available.
   */
  backup_max_age_seconds?: number;
  status: 'ready' | 'attention' | 'unknown' | 'not_applicable';
  code: string;
  databases: Array<ProjectPromotionRecoveryDatabase>;
};

