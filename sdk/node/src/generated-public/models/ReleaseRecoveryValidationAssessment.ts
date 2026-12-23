/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery validation assessment.
 */
export type ReleaseRecoveryValidationAssessment = {
  status: 'target_met' | 'target_missed' | 'insufficient_data';
  /**
   * Before minus after drop-off rate in percentage points when both rates are defined.
   */
  observed_reduction_pp?: number;
};

