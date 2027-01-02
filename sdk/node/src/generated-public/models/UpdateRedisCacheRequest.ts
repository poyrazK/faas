/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * New cache settings. Set evict to allow a resize that drops keys.
 */
export type UpdateRedisCacheRequest = {
  memory_mb?: number;
  eviction_policy?: string;
  evict?: boolean;
  idle_timeout_s?: number;
};

