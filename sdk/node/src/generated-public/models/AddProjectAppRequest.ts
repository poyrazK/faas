/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Names the standalone app to move into the project.
 */
export type AddProjectAppRequest = {
  /**
   * Slug of the standalone app.
   */
  app: string;
  /**
   * Stop serving the app's non-production scopes in the same step instead of refusing the move. Their settings stay.
   */
  stop_scopes?: boolean;
};

