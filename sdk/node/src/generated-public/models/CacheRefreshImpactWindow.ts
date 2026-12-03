/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Request and wake counts for one complete comparison window.
 */
export type CacheRefreshImpactWindow = {
  from: string;
  until: string;
  eligible_gets: number;
  /**
   * Wakes caused by background cache refresh.
   */
  refresh_wakes: number;
  /**
   * Wakes admitted by eligible GET requests.
   */
  request_wakes: number;
};

