/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One active Gregale WAF emergency rule.
 */
export type EdgeWAFEmergencyAppRule = {
  id: string;
  /**
   * What the rule stops.
   */
  title: string;
  /**
   * CVE or advisory the rule answers.
   */
  reference: string;
  /**
   * observe records matches; block answers 403.
   */
  mode: 'observe' | 'block';
  /**
   * The app excludes the rule, so it does not run for this app.
   */
  excluded: boolean;
  /**
   * Matches recorded by the rule in observe over the window; 0 unless matches is observed.
   */
  observed?: number;
  /**
   * Requests the rule answered 403 over the window; 0 unless matches is observed.
   */
  blocked?: number;
};

