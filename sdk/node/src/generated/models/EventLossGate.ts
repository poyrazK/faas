/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The outcome and loss budget of a production event matching check.
 */
export type EventLossGate = {
  status: 'passed' | 'failed' | 'inconclusive';
  max_event_loss: number;
  lost_event_count: number;
  /**
   * Stable decision reason on failed or inconclusive checks.
   */
  code?: string;
  reason?: string;
};

