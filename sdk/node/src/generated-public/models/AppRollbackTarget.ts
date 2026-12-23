/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BindingCheckFinding } from './BindingCheckFinding.js';
/**
 * A candidate revision with its latest known production health, retention, readiness, and blockers.
 */
export type AppRollbackTarget = {
  deployment_id: string;
  manual_until?: string;
  automatic_until?: string;
  undo_until?: string;
  layer_bytes: number;
  revision: number;
  /**
   * Historical production health, one of healthy, failed, stale or unknown.
   */
  health: string;
  observed_at?: string;
  source?: string;
  ready: boolean;
  blocker_code?: string;
  blocker?: string;
  warnings?: Array<BindingCheckFinding>;
};

