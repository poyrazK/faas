/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresSchemaObservation } from './ProjectPromotionPostgresSchemaObservation.js';
/**
 * Durable schema observations from admission and queued dispatch for the approved manifest.
 */
export type ProjectPromotionPostgresSchemaReceipt = {
  admission: ProjectPromotionPostgresSchemaObservation;
  dispatch?: ProjectPromotionPostgresSchemaObservation;
};

