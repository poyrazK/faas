/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A signed-in owner handoff for a missing private preview configuration key.
 */
export type FirstGitPreviewSecretEntry = {
  key: string;
  scope: 'pr-preview' | 'default';
  entry_url: string;
  expires_at: string;
};

