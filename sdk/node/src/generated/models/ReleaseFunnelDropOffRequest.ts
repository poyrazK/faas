/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release funnel drop off request.
 */
export type ReleaseFunnelDropOffRequest = {
  /**
   * One-based step with a following step.
   */
  step: number;
  /**
   * Zero-based index in the saved release review's segment rows.
   */
  segment_index?: number;
};

