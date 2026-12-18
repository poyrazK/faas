/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One HTTP probe and its deployment attribution during production verification.
 */
export type DatabaseSwitchProbe = {
  path: string;
  /**
   * Gateway observation. One of verified, failed, unavailable or superseded.
   */
  status: string;
  http_status?: number;
  observed_deployment_id?: string;
  duration_ms: number;
  checked_at: string;
};

