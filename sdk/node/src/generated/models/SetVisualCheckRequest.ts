/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The pages to compare and what to do when they changed.
 */
export type SetVisualCheckRequest = {
  /**
   * Paths of the app, such as / or /pricing.
   */
  paths: Array<string>;
  width?: number;
  max_difference_percent?: number;
  hold?: boolean;
};

