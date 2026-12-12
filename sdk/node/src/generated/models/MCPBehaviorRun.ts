/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPBehaviorResult } from './MCPBehaviorResult.js';
/**
 * One production candidate's run of the listing's behavior checks.
 */
export type MCPBehaviorRun = {
  /**
   * SHA-256 of the checks that ran.
   */
  checks_sha256: string;
  passed: number;
  failed: number;
  results: Array<MCPBehaviorResult>;
};

