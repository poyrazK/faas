/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Freshness verdict for the latest recorded application verification probe.
 */
export type PostgresRestoreSwitchCheck = {
  passed: boolean;
  status: 'passed' | 'missing' | 'pending' | 'failed' | 'stale' | 'unavailable';
  code: string;
  detail: string;
  next_action: string;
  evaluated_at: string;
  max_age_seconds: number;
  evidence_attempt_id?: string;
  evidence_age_seconds?: number;
  /**
   * Included when the request requires a current target.
   */
  require_current?: boolean;
  /**
   * Current target observation. not_checked means the recorded evidence blocked the gate first.
   */
  current_target?: 'matched' | 'changed' | 'unavailable' | 'not_checked';
};

