/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EdgeWAFEmergencyAppRule } from './EdgeWAFEmergencyAppRule.js';
/**
 * The Gregale WAF emergency rules that check an app's requests, and the ones it excludes.
 */
export type EdgeWAFEmergencyAppResponse = {
  app_id: string;
  /**
   * Active rules (observe or block).
   */
  rules: Array<EdgeWAFEmergencyAppRule>;
  /**
   * Every rule the app excludes, including rules Gregale has since retired.
   */
  exclusions: Array<string>;
  /**
   * Most rules one app can exclude.
   */
  max_exclusions: number;
};

