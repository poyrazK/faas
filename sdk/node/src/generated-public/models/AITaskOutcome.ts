/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Reported outcome of one task.
 */
export type AITaskOutcome = {
  event_id: string;
  status: 'completed' | 'failed';
  /**
   * Required only for a completed task.
   */
  quality_passed?: boolean;
};

