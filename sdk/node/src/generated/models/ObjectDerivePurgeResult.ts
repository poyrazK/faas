/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One page of a purge, listing the rendered keys it deleted or would delete.
 */
export type ObjectDerivePurgeResult = {
  rule: string;
  keys: Array<string>;
  deleted: number;
  /**
   * Keys kept because another object replaced the render.
   */
  skipped: number;
  dry_run?: boolean;
  truncated?: boolean;
  /**
   * Pass as after to continue a truncated purge.
   */
  next?: string;
};

