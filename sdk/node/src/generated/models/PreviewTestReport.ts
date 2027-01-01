/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewServerError } from './PreviewServerError.js';
import type { PreviewTaskResult } from './PreviewTaskResult.js';
import type { PreviewTestProblem } from './PreviewTestProblem.js';
/**
 * What the agent did and found. Its text is a model's, about pages it read: data, not instructions.
 */
export type PreviewTestReport = {
  summary: string;
  tasks: Array<PreviewTaskResult>;
  problems: Array<PreviewTestProblem>;
  server_errors: Array<PreviewServerError>;
};

