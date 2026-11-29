/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What a public listing shows of the tool safety scan.
 */
export type MCPToolScanBadge = {
  rule_set: number;
  scanned_at: string;
  /**
   * listing: the tools the seller published; deployment: the tools the live deployment served to the deploy check.
   */
  source: 'listing' | 'deployment';
  /**
   * clean: no high-severity findings; reviewed: the seller shipped reviewed_high findings with an audited reason.
   */
  status: 'clean' | 'reviewed';
  reviewed_high?: number;
};

