/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPToolScanFinding } from './MCPToolScanFinding.js';
/**
 * A deterministic tool safety scan of the tool, prompt and resource text clients' models read (ADR-20261128135329).
 */
export type MCPToolScan = {
  /**
   * The scanner rule set version.
   */
  rule_set: number;
  scanned_at: string;
  high: number;
  medium: number;
  low: number;
  /**
   * More findings matched than the 100 kept.
   */
  truncated?: boolean;
  findings: Array<MCPToolScanFinding>;
  /**
   * The seller's reason for publishing despite high findings.
   */
  review?: string;
};

