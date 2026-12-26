/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresWriterRelease } from './ProjectPromotionPostgresWriterRelease.js';
/**
 * Staged writer compatibility verdict scoped to a current source qualification and the selected releases.
 */
export type ProjectPromotionPostgresWriterPreflight = {
  qualification_id: string;
  manifest_sha256: string;
  reviewed_base_sha: string;
  status: string;
  code: string;
  next_step: string;
  retryable: boolean;
  source?: ProjectPromotionPostgresWriterRelease;
  destination?: ProjectPromotionPostgresWriterRelease;
};

