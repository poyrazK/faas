/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Save retention follow up request.
 */
export type SaveRetentionFollowUpRequest = {
  name: string;
  follow_up_days?: number;
  /**
   * Optional return rate target in basis points. Set this before the follow-up window ends.
   */
  target_return_rate_bps?: number;
  /**
   * Opt in to a closeout notification when the target is missed. Requires a target and a source retention alert with a configured channel.
   */
  notify_if_target_missed?: boolean;
};

