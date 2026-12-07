/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffRouteRule } from './ReleaseDiffRouteRule.js';
/**
 * An added, removed, or modified gateway rule with its before and after values.
 */
export type ReleaseDiffRoutePolicyChange = {
  rule_id: string;
  change: 'added' | 'removed' | 'changed';
  changed_fields?: Array<string>;
  before?: ReleaseDiffRouteRule;
  after?: ReleaseDiffRouteRule;
};

