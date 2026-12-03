/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts } from './ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts.js';
/**
 * The identity and aggregate state of an approved handler replay selection.
 */
export type ReleaseEventRoutingHandlerRetrySelectionSummary = {
  selection_id: string;
  /**
   * Routing retry batch that owns this selection.
   */
  batch_id?: string;
  created_at: string;
  item_count: number;
  status: 'in_progress' | 'finished';
  /**
   * Number of failed items with no confirmed follow-up success, including items with a follow-up in progress.
   */
  needs_attention_count?: number;
  /**
   * Final counts, present when the selection and its linked replays have settled.
   */
  counts?: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts;
  /**
   * Relative API URL for the exact saved selection.
   */
  results_url: string;
  /**
   * Relative release dashboard URL for the exact saved selection.
   */
  dashboard_url: string;
};

