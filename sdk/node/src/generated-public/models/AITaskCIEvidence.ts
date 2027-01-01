/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The CI run that passed an approved fixture suite.
 */
export type AITaskCIEvidence = {
  run: string;
  suite: string;
  version: number;
  digest: string;
  /**
   * Operator attestation for this reviewed manifest.
   */
  passed: boolean;
};

