/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentServingRelease } from './DeploymentServingRelease.js';
/**
 * Recorded stage and an observation of live traffic in the failed deployment's environment.
 */
export type DeploymentFailureEvidence = {
  /**
   * Last recorded failed stage. Omitted for failures without recorded stage history.
   */
  stage?: string;
  /**
   * Releases receiving traffic at the time of the read. An empty array means none. Omitted when traffic could not be read.
   */
  serving_releases?: Array<DeploymentServingRelease>;
};

