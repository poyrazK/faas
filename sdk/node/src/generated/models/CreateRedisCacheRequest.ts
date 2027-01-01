/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A cache's name, memory, eviction policy and idle timeout.
 */
export type CreateRedisCacheRequest = {
  name: string;
  memory_mb?: number;
  eviction_policy?: string;
  idle_timeout_s?: number;
};

