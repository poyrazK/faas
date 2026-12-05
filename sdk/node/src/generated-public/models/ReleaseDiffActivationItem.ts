/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffActivationSide } from './ReleaseDiffActivationSide.js';
import type { ReleaseDiffProjectActivation } from './ReleaseDiffProjectActivation.js';
import type { ReleaseDiffServingRelease } from './ReleaseDiffServingRelease.js';
/**
 * A deployment serving event with its recorded baseline and previous serving release.
 */
export type ReleaseDiffActivationItem = {
  activation: ReleaseDiffProjectActivation;
  recorded_at: string;
  baseline_status: 'available' | 'unavailable' | 'none' | 'split';
  baseline?: ReleaseDiffActivationSide;
  /**
   * A partial comparison can be reopened using retained baseline evidence.
   */
  baseline_retained?: boolean;
  serving_before?: Array<ReleaseDiffServingRelease>;
  /**
   * The deployment had served before based on recorded routing evidence.
   */
  reactivation: boolean;
};

