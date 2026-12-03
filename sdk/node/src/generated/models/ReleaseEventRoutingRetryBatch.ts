/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingHandlerRetrySelection } from './ReleaseEventRoutingHandlerRetrySelection.js';
import type { ReleaseEventRoutingRetryBatchItem } from './ReleaseEventRoutingRetryBatchItem.js';
import type { ReleaseEventRoutingRetryBatchSummary } from './ReleaseEventRoutingRetryBatchSummary.js';
/**
 * A saved routing retry batch and its item-level results.
 */
export type ReleaseEventRoutingRetryBatch = {
  batch: ReleaseEventRoutingRetryBatchSummary;
  items: Array<ReleaseEventRoutingRetryBatchItem>;
  /**
   * Present and true when retries remain pending or waiting and the caller has deploy access to both apps.
   */
  can_cancel?: boolean;
  latest_handler_retry?: ReleaseEventRoutingHandlerRetrySelection;
};

