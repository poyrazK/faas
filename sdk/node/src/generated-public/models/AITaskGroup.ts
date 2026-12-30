/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskMetrics } from './AITaskMetrics.js';
/**
 * Metrics for one group of tasks in a study.
 */
export type AITaskGroup = (AITaskMetrics & {
  arm: 'control' | 'candidate';
  dimension: 'model' | 'prompt_version' | 'deployment';
  value: string;
});

