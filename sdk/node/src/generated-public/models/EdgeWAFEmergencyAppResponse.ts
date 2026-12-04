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
  /**
   * Window of the match counts; set on GET only.
   */
  window?: '1h' | '24h' | '7d';
  /**
   * Whether the match counts were read: unavailable when the metrics store did not answer, not_configured when none is set up. Set on GET only.
   */
  matches?: 'observed' | 'unavailable' | 'not_configured';
};

