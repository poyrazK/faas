/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One sampled request an edge rule matched, or a request a
 * kind=waf rule detected as a likely attack.
 * Detections carry the CRS rule IDs that scored, their attack
 * categories and the anomaly score, never the matched payload.
 *
 */
export type EdgeRuleEventResponse = {
  id: string;
  rule_id: string;
  /**
   * Empty once the rule is deleted.
   */
  rule_name?: string;
  rule_kind?: string;
  /**
   * matched (enforced rule) and logged (log-mode rule) are rule matches. detected is a kind=waf detection in a sampled request; warned and blocked are kind=waf detections in-path by a warn or block rule (blocked requests were answered with 403). challenged, rejected, solved and failed are kind=challenge outcomes: the challenge page served to a browser, a request that is not a browser navigation answered with 403, a solution that earned a pass, and a solution answered with 403. An enforced challenge rule records these instead of matched. boxed is a client put in a penalty box by the rule, recorded from the request whose refusal tipped it in.
   */
  outcome: 'matched' | 'logged' | 'detected' | 'warned' | 'blocked' | 'challenged' | 'rejected' | 'solved' | 'failed' | 'boxed';
  occurred_at: string;
  request_id?: string;
  method?: string;
  host?: string;
  /**
   * Request path without the query string.
   */
  path?: string;
  /**
   * Trusted client IP, when known.
   */
  client_ip?: string;
  country?: string;
  user_agent?: string;
  /**
   * CRS rule IDs that scored in a kind=waf detection.
   */
  waf_rule_ids?: Array<number>;
  /**
   * CRS attack categories of a kind=waf detection (sqli, xss, lfi, ...).
   */
  waf_categories?: Array<string>;
  /**
   * CRS inbound anomaly score of a kind=waf detection.
   */
  waf_score?: number;
  /**
   * Where in the request a kind=waf detection or a Gregale emergency rule matched, as VARIABLE or VARIABLE:key (ARGS:q, REQUEST_HEADERS:x-api-version, REQUEST_BODY). Never the matched value; a key that may hold it is left off.
   */
  waf_locations?: Array<string>;
};

