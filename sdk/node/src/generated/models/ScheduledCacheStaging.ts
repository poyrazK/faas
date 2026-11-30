/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Private cache preparation and serving gateway readiness for a pending release.
 */
export type ScheduledCacheStaging = {
  state: 'waiting' | 'preparing' | 'staging' | 'ready' | 'refresh_needed';
  ready_gateways: number;
  serving_gateways: number;
  fresh_until?: string;
};

