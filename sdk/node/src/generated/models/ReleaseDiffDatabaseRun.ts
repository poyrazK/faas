/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Evidence about one release command task, independent of its command text.
 */
export type ReleaseDiffDatabaseRun = {
  /**
   * Pending means a declared command is waiting for task admission. Not run means the deployment ended before task admission. Unavailable means the task outcome could not be established.
   */
  status: 'not_configured' | 'pending' | 'not_run' | 'unavailable' | 'queued' | 'restoring' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'cancelled';
  /**
   * The release task ID when a task was recorded.
   */
  task_id?: string;
  started_at?: string;
  finished_at?: string;
};

