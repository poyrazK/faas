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
   * App cgroup memory use in MiB.
   */
  memory_mb: number;
  /**
   * App cgroup memory limit or usable guest memory in MiB.
   */
  memory_limit_mb?: number;
  /**
   * Recent peak app cgroup CPU usage in cores.
   */
  cpu_peak_cores?: number;
};

