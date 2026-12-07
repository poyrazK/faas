/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The exact before and after targets for a preview route check.
 */
export type PreviewRouteVerification = {
  evidence_url: string;
  target_url: string;
  /**
   * Original app-relative GET path confirmed by the caller.
   */
  path: string;
  allowed_app_ids?: Array<string>;
};

