/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recent app cgroup resource usage. Omitted on instances without a fresh sample.
 */
export type AppInstanceResources = {
  sampled_at: string;
  /**
   * App cgroup or estimated guest memory use in MiB.
   */
  memory_mb: number;
  /**
   * Memory limit in MiB for the same scope as memory_mb.
   */
  memory_limit_mb?: number;
  /**
   * Recent peak app cgroup CPU usage in cores.
   */
  cpu_peak_cores?: number;
};

