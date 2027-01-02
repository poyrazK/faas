/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EdgeWAFFieldExclusion } from './EdgeWAFFieldExclusion.js';
/**
 * Inspects matched requests with the OWASP Core Rule Set.
 * Every mode samples requests (bodies included) off the request path
 * and reports detections without blocking them. warn and block also
 * check headers and URL in-path with a smaller rule set at paranoia
 * level 1: warn tags a detected request's response with X-WAF-Warning,
 * block answers it with 403. Request bodies are never blocked. When the
 * app's in-path budget is exhausted a request passes unchecked (counted
 * as inline_skipped). Detections appear in the edge-protection summary
 * and the edge_waf_detections alert preset (Pro and above). Every plan
 * has waf rules; the plan sets how many and the check budget.
 * paranoia_level 2 is on Pro and above. Omitted values are stored as
 * their defaults.
 *
 */
export type EdgeRuleWAFAction = {
  /**
   * warn and block require paranoia_level 1.
   */
  mode?: 'observe' | 'warn' | 'block';
  /**
   * CRS paranoia level. Level 2 detects more and produces more false positives.
   */
  paranoia_level?: number;
  /**
   * Inbound anomaly score at which a request counts as a detection (one critical match scores 5).
   */
  anomaly_threshold?: number;
  /**
   * CRS rule IDs left out of scoring on this route, for known false positives.
   */
  exclude_rule_ids?: Array<number>;
  /**
   * CRS rules left out of scoring for one request field, on one path. Narrower than exclude_rule_ids.
   */
  exclude_fields?: Array<EdgeWAFFieldExclusion>;
  /**
   * Request body prefix inspected. Larger and streaming bodies are inspected up to this size only; larger values use more of the app's inspection budget.
   */
  inspect_body_bytes?: number;
  /**
   * Exact decoded request paths served by a GraphQL endpoint, besides /graphql and /api/graphql. On these paths checks score a GraphQL request's values (string literals in the query, and variables) instead of its query text, which the Core Rule Set reads as SQL. Query text that is not valid GraphQL, and a body that is not well-formed GraphQL-over-HTTP JSON, are still scored as sent. Trailing slashes are ignored.
   */
  graphql_paths?: Array<string>;
};

