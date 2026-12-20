/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskConfig } from './AITaskConfig.js';
/**
 * A task study and its current state.
 */
export type AITaskStudy = (AITaskConfig & {
  id: string;
  created_at: string;
  routes_current: boolean;
});

