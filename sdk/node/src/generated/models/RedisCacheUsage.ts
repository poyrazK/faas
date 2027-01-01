/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Memory, keys and hit counts of a cache. Counters start again when the cache restarts.
 */
export type RedisCacheUsage = {
  sampled_at: string;
  used_memory_bytes: number;
  max_memory_bytes: number;
  used_memory_pct: number;
  keys: number;
  evicted_keys: number;
  expired_keys: number;
  keyspace_hits: number;
  keyspace_misses: number;
  connected_clients: number;
  uptime_seconds: number;
};

