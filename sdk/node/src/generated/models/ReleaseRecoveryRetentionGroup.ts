/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery retention group.
 */
export type ReleaseRecoveryRetentionGroup = {
  from: string;
  until: string;
  /**
   * Accounts that followed the path in the entry window.
   */
  affected: number;
  /**
   * Affected accounts with a completed follow-up window.
   */
  eligible: number;
  /**
   * Eligible accounts that matched the return step during follow-up.
   */
  returned: number;
  /**
   * Share of eligible accounts that returned. Omitted when no account is eligible.
   */
  rate?: number;
};

