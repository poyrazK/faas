/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectDeriveRule } from './ObjectDeriveRule.js';
/**
 * The rules one owner sets on a bucket, replacing that owner's previous rules.
 */
export type ObjectDeriveRulesRequest = {
  rules: Array<ObjectDeriveRule>;
  managed_by?: 'api' | 'manifest';
};

