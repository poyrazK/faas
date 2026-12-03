/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FinancialCostGroup } from './FinancialCostGroup.js';
/**
 * The report's allocations summed by the requested grouping; present only when the request named `by`. The groups add up to the meters' allocated totals.
 */
export type FinancialCostBreakdown = {
  by: 'project' | 'creator' | 'deployer';
  groups: Array<FinancialCostGroup>;
};

