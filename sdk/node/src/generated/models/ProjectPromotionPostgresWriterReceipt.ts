/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresWriterObservation } from './ProjectPromotionPostgresWriterObservation.js';
/**
 * Retained writer checks from admission and queued dispatch. Requires PostgreSQL read access.
 */
export type ProjectPromotionPostgresWriterReceipt = {
  admission: ProjectPromotionPostgresWriterObservation;
  dispatch?: ProjectPromotionPostgresWriterObservation;
};

