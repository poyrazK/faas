/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EdgeRuleCacheActivityRow } from './EdgeRuleCacheActivityRow.js';
/**
 * Observed cache activity over the selected window, grouped by cache rule.
 */
export type EdgeRuleCacheActivity = {
  from: string;
  until: string;
  available: boolean;
  rules: Array<EdgeRuleCacheActivityRow>;
};

