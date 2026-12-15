/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingHandlerRetrySelectionItem } from './ReleaseEventRoutingHandlerRetrySelectionItem.js';
import type { ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts } from './ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts.js';
import type { ReleaseEventRoutingRetryBatchCancellation } from './ReleaseEventRoutingRetryBatchCancellation.js';
/**
 * An approved handler retry selection with the status of its items.
 */
export type ReleaseEventRoutingHandlerRetrySelection = {
  selection_id: string;
  created_at: string;
  /**
   * Source selection for a follow-up retry.
   */
  parent_selection_id?: string;
  /**
   * Subscriber deployment reviewed for a follow-up retry.
   */
  target_deployment_id?: string;
  /**
   * Deadline for holds acquired at follow-up confirmation. Each hold ends earlier if its item leaves the queue.
   */
  receipt_protection_until?: string;
  items: Array<ReleaseEventRoutingHandlerRetrySelectionItem>;
  /**
   * Final counts, present after the selection and its linked replays settle.
   */
  counts?: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts;
  /**
   * Present and true when items remain pending or waiting and the caller has deploy access to both apps.
   */
  can_cancel?: boolean;
  cancellation?: ReleaseEventRoutingRetryBatchCancellation;
};

