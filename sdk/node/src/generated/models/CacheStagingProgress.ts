/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * How many serving gateways have staged the responses for this promotion attempt.
 */
export type CacheStagingProgress = {
  /**
   * Whether this attempt has a valid snapshot awaiting promotion.
   */
  prepared: boolean;
  ready_gateways: number;
  serving_gateways: number;
};

