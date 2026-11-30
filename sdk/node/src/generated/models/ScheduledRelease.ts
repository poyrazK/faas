/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryPresetSpec } from './CanaryPresetSpec.js';
import type { ScheduledCachePreparation } from './ScheduledCachePreparation.js';
import type { ScheduledCacheStaging } from './ScheduledCacheStaging.js';
/**
 * A release built ahead of time that starts its rollout at release_at.
 */
export type ScheduledRelease = {
  id: string;
  app: string;
  deployment_id: string;
  revision?: number;
  release_at: string;
  state: 'scheduled' | 'started' | 'blocked' | 'expired' | 'cancelled' | 'superseded';
  canary?: CanaryPresetSpec;
  notify_channels: Array<string>;
  /**
   * The reason given for releasing into the freezes in overridden_freezes.
   */
  override_freeze?: string;
  overridden_freezes?: Array<string>;
  /**
   * Why a schedule ended without starting, such as release_frozen or not_ready.
   */
  outcome_code?: string;
  outcome_detail?: string;
  scheduled_by: string;
  created_at: string;
  updated_at: string;
  started_at?: string;
  cache_preparation?: ScheduledCachePreparation;
  /**
   * Cache result once the schedule has been decided.
   */
  cache_outcome?: 'prepared' | 'regular_refresh' | 'hold';
  /**
   * Why preparation held the release or why it started with regular refresh.
   */
  cache_detail?: string;
  /**
   * Progress or result of the optional scheduled candidate start.
   */
  cache_candidate_start?: 'starting' | 'already_running' | 'started' | 'failed';
  /**
   * Why the candidate start could not be confirmed.
   */
  cache_candidate_start_detail?: string;
  cache_staging?: ScheduledCacheStaging;
  /**
   * The cutover used responses prepared before the scheduled time.
   */
  cache_used_prestage?: boolean;
  /**
   * The first observed reason the cutover waited. Omitted if no cause was recorded.
   */
  cache_cutover_delay_reason?: 'candidate' | 'cache_preparation' | 'release_gate';
};

