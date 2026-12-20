/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Where a sync writes. Only app targets are offered so far.
 */
export type SecretSyncTarget = {
  kind: 'app';
  /**
   * Slug of the app the sync writes to.
   */
  app?: string;
  /**
   * The secret scope; default when omitted.
   */
  scope?: string;
};

