/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A stopped non-production scope of a standalone app. Its settings stay, so a later deploy to it serves again.
 */
export type StopAppScopeResponse = {
  app: string;
  scope: string;
  /**
   * In-flight deployments cancelled.
   */
  cancelled: number;
  /**
   * Live deployments that stopped serving.
   */
  superseded: number;
};

