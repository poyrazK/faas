/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RedisCacheBindingInfo } from './RedisCacheBindingInfo.js';
import type { RedisCacheUsage } from './RedisCacheUsage.js';
/**
 * A managed Redis-compatible cache. Single reads include its latest usage sample.
 */
export type RedisCache = {
  name: string;
  app_id: string;
  memory_mb: number;
  eviction_policy: string;
  idle_timeout_s: number;
  engine: string;
  host: string;
  port: number;
  status: string;
  state?: string;
  created_at: string;
  bound_apps?: Array<string>;
  bindings?: Array<RedisCacheBindingInfo>;
  usage?: RedisCacheUsage;
};

