/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A matching app and deployment offered by a preview lookup for a commit.
 */
export type PreviewReleaseChoice = {
  app: string;
  app_id: string;
  preview_app: string;
  /**
   * Zero for a repository preview without a pull request.
   */
  pr_number: number;
  deployment_id: string;
  status: string;
};

