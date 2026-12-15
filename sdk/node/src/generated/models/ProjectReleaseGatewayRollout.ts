/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Current replay progress for the recorded edit across registered serving gateways. Counts apply when status is observed.
 */
export type ProjectReleaseGatewayRollout = {
  status: 'observed' | 'unavailable';
  observed_at?: string;
  serving: number;
  /**
   * Gateways with fresh progress at or beyond the edit.
   */
  caught_up: number;
  /**
   * Gateways with fresh progress before the edit.
   */
  behind: number;
  /**
   * Gateways without fresh progress from their current process.
   */
  unknown: number;
};

