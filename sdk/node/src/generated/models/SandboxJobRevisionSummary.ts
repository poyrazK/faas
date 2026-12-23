/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retained execution counts and measurements for a single sandbox job revision.
 */
export type SandboxJobRevisionSummary = {
  definition: {
    name: string;
    revision: number;
  };
  ram_mb: number;
  timeout_seconds: number;
  docker: boolean;
  jobs: number;
  cancelled: number;
  successes: number;
  retried_jobs: number;
  timed_jobs: number;
  compute_jobs: number;
  success_rate?: number;
  retry_rate?: number;
  median_command_ms?: number;
  mean_compute_mb_seconds?: number;
};

