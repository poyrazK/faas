/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FlagExperimentAISpend } from './FlagExperimentAISpend.js';
import type { FlagExperimentIssuesSpend } from './FlagExperimentIssuesSpend.js';
/**
 * One variant's AI gateway use and issue events, per exposed customer; descriptive, with no significance test.
 */
export type FlagExperimentSpend = {
  variant: string;
  exposed: number;
  ai: FlagExperimentAISpend;
  issues: FlagExperimentIssuesSpend;
};

