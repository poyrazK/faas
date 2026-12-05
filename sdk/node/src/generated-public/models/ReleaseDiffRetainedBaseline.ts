/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffSide } from './ReleaseDiffSide.js';
/**
 * Evidence available from an activation receipt after its baseline deployment has been pruned.
 */
export type ReleaseDiffRetainedBaseline = {
  release: ReleaseDiffSide;
  /**
   * Runtime fields covered by this comparison, including fields that are unchanged.
   */
  runtime_fields: Array<string>;
  /**
   * Diff sections for which evidence could not be compared.
   */
  unavailable_sections: Array<string>;
};

