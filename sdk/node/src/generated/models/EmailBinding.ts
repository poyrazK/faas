/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An app's keyless email binding in one environment.
 */
export type EmailBinding = {
  app: string;
  /**
   * production for the production lane, else the environment's name.
   */
  environment: string;
  created_at: string;
};

