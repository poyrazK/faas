/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A proposed source edit to validate against a recorded promotion failure.
 */
export type PromotionRepairPatchRequest = {
  /**
   * Git unified diff.
   */
  patch?: string;
  /**
   * Restore and verify the handler from the recorded passing release.
   */
  propose?: boolean;
  /**
   * Optional synthetic test values.
   */
  fixture?: Record<string, any>;
};

