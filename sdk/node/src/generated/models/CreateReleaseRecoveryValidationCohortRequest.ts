/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Create release recovery validation cohort request.
 */
export type CreateReleaseRecoveryValidationCohortRequest = {
  name: string;
  /**
   * Fix activation on the saved comparison (in CreateReleaseRecoveryValidationCohortRequest).
   */
  activation_id: string;
  /**
   * Zero-based index in the saved segment rows (in CreateReleaseRecoveryValidationCohortRequest).
   */
  segment_index: number;
};

