/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Says an anonymous identifier, such as one a web page kept before sign-in, is a user. Only hashes of both identifiers are stored.
 */
export type AnalyticsIdentify = {
  anonymous_id: string;
  subject: string;
  /**
   * Profile values to set for the user, such as plan or company. Values already on the profile under other keys are kept.
   */
  properties?: Record<string, string>;
};

