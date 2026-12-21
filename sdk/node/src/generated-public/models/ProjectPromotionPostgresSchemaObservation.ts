/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresSchemaGate } from './ProjectPromotionPostgresSchemaGate.js';
/**
 * PostgreSQL schema verdict and observation time for one promotion check.
 */
export type ProjectPromotionPostgresSchemaObservation = {
  checked_at: string;
  verdict: ProjectPromotionPostgresSchemaGate;
};

