/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Which pages of an app are compared when it is released.
 */
export type VisualCheckSettings = {
  app: string;
  enabled: boolean;
  paths: Array<string>;
  /**
   * Browser width in CSS pixels.
   */
  width?: number;
  /**
   * Share of a page that may differ before it counts as changed.
   */
  max_difference_percent: number;
  /**
   * A changed release waits in its first canary stage until someone accepts it.
   */
  hold: boolean;
  enabled_at?: string;
  updated_by?: string;
};

