/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recovery details for the original invocation and the exact retry generation.
 */
export type ReleaseEventRoutingHandlerRetryItemRecovery = {
  /**
   * Whether a stored follow-up is in progress or has a confirmed success for the exact replay.
   */
  status: 'needs_attention' | 'pending' | 'recovered';
  /**
   * Follow-up selection supporting the reported status when one is retained.
   */
  followup_selection_id?: string;
  /**
   * Exact replay recorded by that follow-up.
   */
  followup_replay_invocation_id?: string;
  /**
   * Relative API URL for the supporting follow-up selection.
   */
  followup_results_url?: string;
  /**
   * Relative release dashboard URL for the supporting follow-up selection.
   */
  followup_dashboard_url?: string;
};

