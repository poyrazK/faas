/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresSchemaRow } from './ProjectPromotionPostgresSchemaRow.js';
/**
 * Verdict for the requested schema check, without catalog definitions.
 */
export type ProjectPromotionPostgresSchemaGate = {
  manifest_sha256?: string;
  status: 'match' | 'drift' | 'unknown';
  code: string;
  next_step: string;
  databases: Array<ProjectPromotionPostgresSchemaRow>;
};

