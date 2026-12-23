/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPListingTool } from './MCPListingTool.js';
/**
 * A sold MCP server's listing to publish: the tools are those the server lists now.
 */
export type PutMCPListingRequest = {
  title: string;
  /**
   * One or two sentences on what the server does.
   */
  summary?: string;
  /**
   * The MCP endpoint, https on the app's own host.
   */
  endpoint: string;
  tools: Array<MCPListingTool>;
  /**
   * MCP registry name, such as io.github.<user>/<server>; enables server.json.
   */
  registry_name?: string;
  /**
   * Show the open customer count on the page.
   */
  show_usage?: boolean;
  /**
   * Show availability, errors and latency from real calls on the page (needs the server status release to turn on).
   */
  show_status?: boolean;
  /**
   * The live server's format-2 MCP catalog contract, at most 1,000,000 bytes. Production deploys are then held to it. Without it a republish keeps the contract production deploys are held to now, and its probe_secret, unless drop_contract is set.
   */
  contract?: Record<string, any>;
  /**
   * Republish without a contract, which ends the tool contract gate. Exclusive with contract.
   */
  drop_contract?: boolean;
  /**
   * App secret holding a bearer token the gate sends when listing a candidate's tools, for a server that checks credentials itself. Needs a contract, sent or kept; empty on a republish that keeps the contract keeps the current one.
   */
  probe_secret?: string;
  /**
   * Publish despite high-severity tool safety scan findings: the seller's audited reason the flagged text is safe. Without it such findings refuse the publish (422 mcp_tool_scan_blocked).
   */
  scan_review_reason?: string;
  /**
   * Example calls with expected results, in the gregale-mcp.tests.json format (version 1, at most 20 cases, 65,536 bytes), that every production deploy must pass; a deploy that fails one is refused with mcp_behavior_failed unless a behavior override admits it. Cases are tool, resource or prompt calls (no auth cases). Tool cases may call only tools whose annotations declare readOnlyHint: true. Results match as a JSON subset unless a case sets match: exact. Needs a contract. Without it (or with null) a republish keeps the stored checks, unless drop_behavior_checks is set.
   */
  behavior_checks?: Record<string, any>;
  /**
   * Remove the listing's behavior checks. Exclusive with behavior_checks.
   */
  drop_behavior_checks?: boolean;
};

