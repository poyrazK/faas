/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentScoringCriterion } from './HostedAgentScoringCriterion.js';
/**
 * The model that grades a version's runs, its criteria and its monthly budget.
 */
export type HostedAgentScoring = {
  provider?: string;
  model: string;
  criteria: Array<HostedAgentScoringCriterion>;
  sample?: number;
  monthly_budget_millicents: number;
};

