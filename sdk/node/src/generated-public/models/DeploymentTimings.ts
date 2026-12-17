/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recorded wall-clock intervals in milliseconds. Intervals can overlap. Unavailable or unfinished intervals are omitted.
 */
export type DeploymentTimings = {
  /**
   * Build enqueue to worker start.
   */
  build_queue_ms?: number;
  /**
   * Worker start to build finish, including cache lookup.
   */
  build_execution_ms?: number;
  /**
   * Successful worker finish to the end of the enclosing image_build stage, including handoff time.
   */
  post_build_image_ms?: number;
  /**
   * Hosting verification start to completion, including retries. Can overlap snapshot preparation.
   */
  hosting_verification_ms?: number;
  /**
   * Deployment creation to the first successfully completed readiness stage. Excludes client upload time.
   */
  time_to_ready_ms?: number;
};

