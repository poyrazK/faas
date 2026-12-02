/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEfficiencyMeasurements } from './ReleaseEfficiencyMeasurements.js';
/**
 * One production window compared around a release.
 */
export type ReleaseEfficiencyWindow = {
  deployment_id?: string;
  from: string;
  until: string;
  requests: number;
  /**
   * Responses with HTTP status 2xx.
   */
  successful_requests: number;
  measurements?: ReleaseEfficiencyMeasurements;
};

