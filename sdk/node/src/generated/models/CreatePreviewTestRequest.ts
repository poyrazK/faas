/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The pull request to test.
 */
export type CreatePreviewTestRequest = {
  pull_request: number;
  /**
   * Used for this test instead of the app's tasks.
   */
  tasks?: Array<string>;
};

