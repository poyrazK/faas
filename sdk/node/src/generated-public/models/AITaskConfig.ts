/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Arms and measurement settings of a task study.
 */
export type AITaskConfig = {
  task_type: string;
  control_route: string;
  candidate_route: string;
  min_completion_percent: number;
  min_quality_percent: number;
  max_p95_ms: number;
  deadline_minutes: number;
};

