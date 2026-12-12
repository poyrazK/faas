/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Short-lived credentials scoped to the selected staged deployment check.
 */
export type StagedDeploymentCheckAccess = {
  deployment_id: string;
  /**
   * Private exact-deployment access link with a short-lived credential in the fragment.
   */
  access_url: string;
  /**
   * App-relative staged GET path.
   */
  path: string;
};

