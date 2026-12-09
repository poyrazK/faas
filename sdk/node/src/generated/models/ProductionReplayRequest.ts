/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select a recorded production request to replay on an exact release.
 */
export type ProductionReplayRequest = {
  deployment_id: string;
  /**
   * Synthetic JSON fixture for the isolated runtime.
   */
  fixture: Record<string, any>;
};

