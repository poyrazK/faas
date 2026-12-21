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
   * A browser key, in a profile change or an identity's properties, named a subject with no profile that links to no user with one.
   */
  unknown_subject: number;
  /**
   * The environment already keeps as many profiles as its plan allows (Hobby 1,000, Pro 50,000, Scale 500,000).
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

