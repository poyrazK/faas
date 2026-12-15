/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingHandlerFollowupPreviewItem } from './ReleaseEventRoutingHandlerFollowupPreviewItem.js';
/**
 * Eligible follow-up handler replays after a newer release restored a tested route.
 */
export type ReleaseEventRoutingHandlerFollowupPreview = {
  /**
   * Serving release window to confirm.
   */
  target_window_id?: string;
  /**
   * Subscriber deployment that would run the follow-up.
   */
  target_deployment_id?: string;
  /**
   * Present and true when the caller can confirm eligible items.
   */
  can_confirm?: boolean;
  items: Array<ReleaseEventRoutingHandlerFollowupPreviewItem>;
};

