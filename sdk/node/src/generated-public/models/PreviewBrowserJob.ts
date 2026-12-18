/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * GitHub Actions attempt associated with a selected preview release. Browser check evidence is reported separately.
 */
export type PreviewBrowserJob = {
  /**
   * Status of the GitHub job, such as queued, running, cancelled, or failed_before_report.
   */
  status: string;
  /**
   * GitHub link for the specific job or workflow attempt.
   */
  url: string;
  attempt: number;
  run_id?: string;
  job_id?: string;
  github_deployment_id?: string;
  /**
   * Exact Gregale release that triggered this attempt.
   */
  deployment_id: string;
  /**
   * Parent app slug of the triggering workload.
   */
  parent_app: string;
  /**
   * Preview slug of the triggering workload.
   */
  preview: string;
  /**
   * First failing GitHub job step, when available.
   */
  failed_step?: string;
};

