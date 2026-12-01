/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPBehaviorRun } from './MCPBehaviorRun.js';
import type { MCPContractChange } from './MCPContractChange.js';
import type { MCPToolScan } from './MCPToolScan.js';
/**
 * One production candidate's comparison with the tool contract.
 */
export type MCPContractCheck = {
  deployment_id: string;
  verdict: 'unchanged' | 'compatible' | 'review' | 'breaking' | 'unverified';
  baseline_sha256: string;
  /**
   * Absent when the catalog could not be listed (unverified).
   */
  contract_sha256?: string;
  overridden: boolean;
  changes: Array<MCPContractChange>;
  checked_at: string;
  /**
   * When the candidate went live.
   */
  accepted_at?: string;
  tool_scan?: MCPToolScan;
  /**
   * High scan findings the baseline had not reviewed; they need a tool_scan override.
   */
  tool_scan_new_high?: number;
  tool_scan_overridden?: boolean;
  behavior?: MCPBehaviorRun;
  /**
   * A behavior override admitted the failed checks.
   */
  behavior_overridden?: boolean;
};

