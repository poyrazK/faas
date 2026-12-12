/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The eligibility verdict for one saved route on a running candidate.
 */
export type DeploymentCachePreflightRoute = {
  path: string;
  result: 'eligible' | 'needs_attention' | 'waiting';
  reason?: 'candidate_not_running' | 'rule_changed' | 'response_unavailable' | 'unexpected_status' | 'response_too_large' | 'incomplete_response' | 'sets_cookie' | 'cache_control' | 'unsupported_vary' | 'invalid_cache_tags';
  /**
   * Status returned by the candidate, when available.
   */
  http_status?: number;
};

