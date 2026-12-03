/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A recorded canary step with its target traffic share and times.
 */
export type DebugCompareRolloutStage = {
  id: string;
  step: number;
  target_traffic_percent: number;
  started_at: string;
  /**
   * Exclusive end of the recorded traffic split. Omitted while it remains active.
   */
  ended_at?: string;
};

