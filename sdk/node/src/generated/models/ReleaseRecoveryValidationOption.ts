/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery validation option.
 */
export type ReleaseRecoveryValidationOption = {
  days: 1 | 3 | 7;
  /**
   * Earliest time both comparison periods have a complete conversion window.
   */
  ready_at: string;
  /**
   * Retained events support the full comparison at the later of now and ready_at.
   */
  available: boolean;
};

