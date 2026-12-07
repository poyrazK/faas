/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Either project and environment, or app with an optional scope (default "default").
 */
export type CreateSecretGroupLinkRequest = {
  /**
   * Slug of the project whose environment receives the keys.
   */
  project?: string;
  /**
   * Slug of that project environment.
   */
  environment?: string;
  /**
   * Slug of the app that receives the keys.
   */
  app?: string;
  /**
   * The app's deployment scope; default "default".
   */
  scope?: string;
};

