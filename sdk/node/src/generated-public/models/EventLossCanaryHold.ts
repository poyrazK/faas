/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An active cumulative event loss hold or the hold that led to automatic rollback.
 */
export type EventLossCanaryHold = {
  started_at: string;
  deadline_at: string;
  /**
   * The exact serving deployment recorded when the hold began.
   */
  predecessor_deployment_id?: string;
};

