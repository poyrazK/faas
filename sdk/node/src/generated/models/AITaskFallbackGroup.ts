/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Exclusive task bucket. Passes require a completed task and positive app verdict. Recorded spend includes all positions and failed work.
 */
export type AITaskFallbackGroup = {
  tasks: number;
  passed: number;
  /**
   * Assigned tasks still lacking an outcome including overdue reports.
   */
  unreported: number;
  recorded_millicents: number;
};

