/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Funnel alert history entry.
 */
export type FunnelAlertHistoryEntry = {
  id: string;
  occurred_at: string;
  transition: 'fired' | 'recovered';
  /**
   * Previous conversion minus current conversion as a fraction.
   */
  drop: number;
};

