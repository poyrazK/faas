/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RegressionRepairRegistration } from './RegressionRepairRegistration.js';
/**
 * The reviewed draft registered for a production regression incident.
 */
export type RegressionIncidentRepair = (RegressionRepairRegistration & {
  /**
   * The GitHub repository of the failing release.
   */
  repository: string;
});

