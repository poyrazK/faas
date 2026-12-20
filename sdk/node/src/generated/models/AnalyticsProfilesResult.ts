/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A batch's profile changes by outcome.
 */
export type AnalyticsProfilesResult = {
  /**
   * Profiles written.
   */
  updated: number;
  /**
   * A browser key named a subject that has no profile and is linked to no user.
   */
  unknown_subject: number;
  /**
   * The environment already keeps as many profiles as its plan allows (Hobby 10,000, Pro 100,000, Scale 1,000,000).
   */
  limit: number;
  /**
   * A subject, key or value is malformed, or the change sets and removes nothing.
   */
  invalid: number;
  /**
   * Values left out because the profile already holds 10 keys or the environment 50 distinct keys.
   */
  dropped_keys: number;
};

