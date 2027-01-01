/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The arm a task was assigned to in a study.
 */
export type AITaskAssignment = {
  task_id: string;
  trace_id: string;
  route_id: string;
  arm: 'control' | 'candidate';
  started_at: string;
};

