/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A whole settled 15-minute window with conservative bounds for the number of latency budget breaches.
 */
export type RouteMonitorRegressionWindow = {
  from: string;
  until: string;
  requests: number;
  breach_min: number;
  breach_max: number;
};

