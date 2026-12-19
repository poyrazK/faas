/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release retention assessment.
 */
export type ReleaseRetentionAssessment = {
  status: 'target_met' | 'target_missed' | 'insufficient_data';
  /**
   * After minus before return rate in percentage points when both groups have eligible accounts.
   */
  observed_improvement_pp?: number;
};

