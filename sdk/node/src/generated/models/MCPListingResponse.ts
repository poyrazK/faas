/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPListingTool } from './MCPListingTool.js';
import type { MCPToolScan } from './MCPToolScan.js';
/**
 * A sold MCP server's published listing, as its owner sees it.
 */
export type MCPListingResponse = {
  app: string;
  title: string;
  /**
   * What the server does, as the seller wrote it.
   */
  summary: string;
  endpoint: string;
  tools: Array<MCPListingTool>;
  registry_name?: string;
  show_usage: boolean;
  show_status?: boolean;
  /**
   * Bumped on every publish.
   */
  version: number;
  published_at: string;
  /**
   * The public listing page.
   */
  page_url: string;
  /**
   * The registry server.json, when registry_name is set.
   */
  server_json_url?: string;
  /**
   * The published tool contract's digest; absent when the listing is not gated.
   */
  contract_sha256?: string;
  /**
   * The app secret the gate sends as a bearer token.
   */
  probe_secret?: string;
  tool_scan?: MCPToolScan;
  /**
   * The stored behavior checks, every comparison's match explicit.
   */
  behavior_checks?: Record<string, any>;
  /**
   * SHA-256 of the stored behavior checks.
   */
  behavior_checks_sha256?: string;
};

