/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type StagedPreviewRouteRequest = {
  url: string;
  /**
   * Original app-relative GET path without a query.
   */
  path: string;
  /**
   * Exact staged production deployment ID from the comparison.
   */
  deployment_id: string;
  allowed_app_ids?: Array<string>;
};

