/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIDevelopmentCall } from './AIDevelopmentCall.js';
import type { AIDevelopmentToken } from './AIDevelopmentToken.js';
/**
 * An app's scoped development usage and the account's pilot totals.
 */
export type AIDevelopmentOverview = {
  tokens: Array<AIDevelopmentToken>;
  calls: Array<AIDevelopmentCall>;
  pilot: boolean;
  pilot_calls: number;
  pilot_cost_millicents: number;
  first_pilot_success_at?: string;
  upgraded_after_pilot: boolean;
};

