/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Mutually exclusive final outcomes for every item in the selection.
 */
export type ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts = {
  total: number;
  /**
   * The linked replay succeeded.
   */
  succeeded: number;
  /**
   * The linked replay failed, was dead-lettered, expired, or was superseded.
   */
  failed: number;
  /**
   * The selected item or its linked replay was cancelled.
   */
  cancelled: number;
  /**
   * The item stopped before linking a replay for a reason other than cancellation.
   */
  skipped: number;
  /**
   * The linked replay settled with missing or inconclusive evidence.
   */
  unavailable: number;
};

