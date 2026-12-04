/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Preparation and outcome for the final canary promotion.
 */
export type CanaryCachePreparation = {
  state: 'queued' | 'preparing' | 'ready' | 'failed' | 'prepared' | 'regular_refresh' | 'cancelled';
  policy: 'hold' | 'regular_refresh';
  detail?: string;
  requested_at: string;
  /**
   * When the final rollout checks first passed for this cache plan.
   */
  checks_passed_at?: string;
  /**
   * Preparation started during the final canary stage.
   */
  prestaged?: boolean;
  ready_at?: string;
  cutover_at?: string;
  fresh_until?: string;
  /**
   * The exact failed preparation that can accept a recovery choice.
   */
  hold_id?: string;
  held_at?: string;
  recovery_action?: 'retry' | 'regular_refresh';
  recovery_at?: string;
  recovery_actor?: string;
};

