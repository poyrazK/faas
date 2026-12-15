/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The approval setting that applies to the account's agents or to one agent.
 */
export type AgentApprovalSettingsResponse = {
  /**
   * The agent connection; absent for the account default.
   */
  connection_id?: string;
  /**
   * Kinds of action a person must approve, the organization's floor included.
   */
  approval_categories: Array<string>;
  /**
   * Where the setting comes from.
   */
  source: 'connection' | 'account' | 'default';
  /**
   * The organization's minimum, when it set one.
   */
  floor?: Array<string>;
};

