/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Answer to a restart scoped to one environment that found nothing of it running.
 */
export type AppRestartNotRunningResponse = {
  /**
   * Always true: nothing restarted, and the environment's next wake boots with the current configuration.
   */
  not_running: boolean;
};

