/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One place a secret group's keys reach.
 */
export type SecretGroupLink = {
  id: string;
  target: 'environment' | 'app';
  /**
   * Project slug of an environment link.
   */
  project?: string;
  /**
   * Project environment slug of an environment link.
   */
  environment?: string;
  /**
   * App slug of an app link.
   */
  app?: string;
  /**
   * Deployment scope of an app link.
   */
  scope?: string;
  created_at: string;
};

