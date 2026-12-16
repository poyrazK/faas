/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The account's sending standing. Paused, suspended and held accounts cannot send until Gregale reviews them.
 */
export type EmailStanding = {
  state: 'ok' | 'warned' | 'paused' | 'suspended' | 'held';
  reason?: string;
  samples?: number;
  bounces?: number;
  complaints?: number;
};

