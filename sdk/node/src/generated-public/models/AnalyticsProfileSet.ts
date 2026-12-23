/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A change to one user's profile: up to 10 current string values, such as plan or company, that subject queries filter by (where profile.KEY) and break down by (by profile:KEY). Only a hash of the subject is stored. At least one of properties and unset is required.
 */
export type AnalyticsProfileSet = {
  /**
   * The user, or an anonymous identifier linked to one.
   */
  subject: string;
  /**
   * Values to set. Other keys keep their values.
   */
  properties?: Record<string, string>;
  /**
   * Keys to remove from the profile.
   */
  unset?: Array<string>;
};

