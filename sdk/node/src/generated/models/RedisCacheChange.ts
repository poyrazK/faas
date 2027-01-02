/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RedisCache } from './RedisCache.js';
/**
 * The cache after a change, and the deployment that applies it.
 */
export type RedisCacheChange = {
  cache: RedisCache;
  deployment_id: string;
  up_to_date?: boolean;
};

