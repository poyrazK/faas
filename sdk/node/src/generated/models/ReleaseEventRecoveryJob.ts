/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecutionSummary } from './EventRecoveryExecutionSummary.js';
/**
 * Routing and execution progress for a job approved after a release rollback.
 */
export type ReleaseEventRecoveryJob = {
  job_id: string;
  /**
   * Incident whose confirmed misses this backfill recovers.
   */
  routing_incident_id?: string;
  subscription_id: string;
  items_url: string;
  /**
   * Backfill routing state.
   */
  state: 'running' | 'completed' | 'completed_with_failures' | 'cancelled' | 'expired' | 'failed';
  created_at: string;
  /**
   * When backfill routing finished.
   */
  completed_at?: string;
  /**
   * When success was recorded for the last selected handler. Present when every selected handler has saved success evidence.
   */
  verified_at?: string;
  selected_count: number;
  routing_pending: number;
  routing_failed: number;
  routing_cancelled: number;
  routing_skipped: number;
  execution: EventRecoveryExecutionSummary;
};

