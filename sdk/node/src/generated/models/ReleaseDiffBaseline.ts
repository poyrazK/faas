/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffProjectActivation } from './ReleaseDiffProjectActivation.js';
import type { ReleaseDiffServingRelease } from './ReleaseDiffServingRelease.js';
/**
 * How the baseline was chosen. A recorded split can require an explicit baseline selection.
 */
export type ReleaseDiffBaseline = {
  source: 'explicit_pair' | 'recorded_at_first_traffic' | 'recorded_at_project_activation' | 'inferred_from_history';
  recorded_at?: string;
  /**
   * Releases and their weights before the target first received traffic.
   */
  serving_before?: Array<ReleaseDiffServingRelease>;
  project_activation?: ReleaseDiffProjectActivation;
};

