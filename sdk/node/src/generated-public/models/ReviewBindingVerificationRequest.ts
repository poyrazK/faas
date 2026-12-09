/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RestoredObjectProbe } from './RestoredObjectProbe.js';
/**
 * Application deployment and binding selection to review without admitting work.
 */
export type ReviewBindingVerificationRequest = {
  /**
   * Checked restore probes keyed by managed binding prefix. Inputs must match the stored release policy and are omitted from the response.
   */
  object_storage_probes?: Record<string, RestoredObjectProbe>;
  /**
   * Exact deployment; omission selects the current live deployment once.
   */
  deployment_id?: string;
  service_targets?: Record<string, string>;
};

