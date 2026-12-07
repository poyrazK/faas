/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionReplay } from './ProductionReplay.js';
import type { ProductionReplayDraftPlan } from './ProductionReplayDraftPlan.js';
import type { ProductionReplayRelease } from './ProductionReplayRelease.js';
/**
 * The saved GitHub draft and its exact source revision.
 */
export type ProductionReplayDraft = {
  comparison_id: string;
  status: 'not_submitted' | 'submission_pending' | 'draft_changed' | 'commit_changed' | 'base_changed' | 'pending_preview' | 'waiting_for_merge_record' | 'awaiting_verification' | 'verifying' | 'verified' | 'failed' | 'unavailable';
  plan?: ProductionReplayDraftPlan;
  pull_request_url?: string;
  preview?: string;
  /**
   * Exact private preview deployment used as the artifact source.
   */
  deployment_id?: string;
  verification?: ProductionReplay;
  production?: ProductionReplayRelease;
};

