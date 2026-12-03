/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ReleaseEventRoutingHandlerFollowupPreviewItem = {
  /**
   * One-based routing batch position.
   */
  position: number;
  /**
   * Original replay recorded by the source selection.
   */
  replay_invocation_id?: string;
  eligible: boolean;
  reason?: 'outcome_not_retryable' | 'receipt_unavailable' | 'replay_unavailable' | 'target_unavailable' | 'already_replayed';
};

