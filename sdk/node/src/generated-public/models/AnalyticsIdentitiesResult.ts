/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A batch's identities by outcome.
 */
export type AnalyticsIdentitiesResult = {
  /**
   * Made or changed a link.
   */
  linked: number;
  /**
   * The link already held.
   */
  unchanged: number;
  /**
   * The anonymous identifier links to another user and a browser key cannot change it, or the link would merge two users.
   */
  conflict: number;
  /**
   * The user already has 100 anonymous identifiers.
   */
  limit: number;
  /**
   * An identifier is empty or has characters outside printable ASCII.
   */
  invalid: number;
};

