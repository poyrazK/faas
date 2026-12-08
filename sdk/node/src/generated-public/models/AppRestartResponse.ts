/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Correlation handle for an accepted app restart.
 */
export type AppRestartResponse = {
  /**
   * Wake id stamped on the replacement instance and wake timeline. Absent when not_running.
   */
  wake_id?: string;
  /**
   * A restart scoped to one environment found nothing of it running, so nothing restarted; its next wake boots with the current configuration.
   */
  not_running?: boolean;
};

