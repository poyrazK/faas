/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Where a sync writes. An app scope (app, scope), a project environment (project, environment) or a personal secret group (group).
 */
export type SecretSyncTarget = {
  kind: 'app' | 'project_environment' | 'secret_group';
  /**
   * Slug of the app the sync writes to.
   */
  app?: string;
  /**
   * The secret scope; default when omitted.
   */
  scope?: string;
  /**
   * Slug of the project whose environment the sync writes to.
   */
  project?: string;
  /**
   * The project environment the sync writes to.
   */
  environment?: string;
  /**
   * Name of the secret group the sync writes to.
   */
  group?: string;
};

