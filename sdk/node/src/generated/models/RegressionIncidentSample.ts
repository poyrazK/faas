/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One specific failed request captured at detection. The reference remains when the row expires.
 */
export type RegressionIncidentSample = {
  telemetry_id: string;
  received_at: string;
  http_status: number;
  /**
   * Whether the original evidence is available under current debugger retention.
   */
  retained: boolean;
};

