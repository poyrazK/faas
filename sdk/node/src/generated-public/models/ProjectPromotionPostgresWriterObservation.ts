/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresWriterGate } from './ProjectPromotionPostgresWriterGate.js';
/**
 * PostgreSQL writer verdict and observation time for one promotion check.
 */
export type ProjectPromotionPostgresWriterObservation = {
  checked_at: string;
  verdict: ProjectPromotionPostgresWriterGate;
};

