/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The effective comparison window and any retention or settlement adjustments.
 */
export type DebugCompareWindow = {
  start: string;
  /**
   * Exclusive window end.
   */
  end: string;
  /**
   * Plan retention shortened the start.
   */
  retention_clamped: boolean;
  /**
   * The automatic target window ends at the latest settled minute.
   */
  settling_clamped?: boolean;
};

