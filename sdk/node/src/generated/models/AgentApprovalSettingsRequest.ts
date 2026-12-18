/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Kinds of action a person must approve: category names, or ["all"] or ["none"] alone.
 */
export type AgentApprovalSettingsRequest = {
  approval_categories: Array<'delete' | 'production' | 'credentials' | 'billing' | 'undo' | 'all' | 'none'>;
};

