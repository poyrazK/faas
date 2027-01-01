/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskGroup } from './AITaskGroup.js';
import type { AITaskMetrics } from './AITaskMetrics.js';
import type { AITaskRecommendation } from './AITaskRecommendation.js';
import type { AITaskStudy } from './AITaskStudy.js';
/**
 * A task study's measured results and recommendation.
 */
export type AITaskReport = {
  study: AITaskStudy;
  as_of: string;
  control: AITaskMetrics;
  candidate: AITaskMetrics;
  groups: Array<AITaskGroup>;
  recommendation: AITaskRecommendation;
};

