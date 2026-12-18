/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type CreateReleaseRecoveryValidationCohortRequest = {
  name: string;
  /**
   * Fix activation on the saved comparison.
   */
  activation_id: string;
  /**
   * Zero-based index in the saved segment rows.
   */
  segment_index: number;
};

