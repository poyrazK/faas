/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An exact Git preview operation that a developer or assistant can resume.
 */
export type FirstGitPreviewOperation = {
  operation_id: string;
  /**
   * Opt in to automatic private previews for eligible pull requests on the reviewed base branch. Only accepted when enabling previews.
   */
  repository_scope?: boolean;
  /**
   * Request a new GET on preview verify even if a saved proof exists.
   */
  fresh_probe?: boolean;
  /**
   * Stage or recover a first production build at zero traffic from this verified repository preview.
   */
  stage_production?: boolean;
  /**
   * Review or recover first public activation of the verified production stage.
   */
  activate_production?: boolean;
  /**
   * Signed review token required on apply after explicit approval of the public release.
   */
  activation_review?: string;
};

