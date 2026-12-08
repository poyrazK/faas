/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Approves the exact handler replays in a retained follow-up preview.
 */
export type ReleaseEventRoutingHandlerFollowupRequest = {
  /**
   * Unique request key scoped to the retry batch and actor.
   */
  idempotency_key: string;
  /**
   * Serving window from the follow-up preview.
   */
  target_window_id: string;
  /**
   * Hold the selected receipts still retained at confirmation for up to 24 hours while their follow-up items wait to queue.
   */
  protect_receipts?: boolean;
  /**
   * Eligible batch positions explicitly chosen from the preview.
   */
  positions: Array<number>;
};

