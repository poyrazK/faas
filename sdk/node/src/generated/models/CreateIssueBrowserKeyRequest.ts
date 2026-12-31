/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A new browser key for one app.
 */
export type CreateIssueBrowserKeyRequest = {
  name: string;
  /**
   * Environment its errors are filed under; application, the default, is production.
   */
  environment?: string;
  /**
   * https origins such as https://shop.example; http only for localhost.
   */
  allowed_origins: Array<string>;
};

