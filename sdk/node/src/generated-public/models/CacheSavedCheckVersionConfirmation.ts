/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Identifies the saved check and expected version the caller reviewed.
 */
export type CacheSavedCheckVersionConfirmation = {
  check_id: string;
  /**
   * The expected version shown on the existing check. An empty value represents an unset version.
   */
  expected_content_version: string;
};

