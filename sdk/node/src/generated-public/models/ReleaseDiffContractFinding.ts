/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A contract difference at a specific operation, response, or schema location.
 */
export type ReleaseDiffContractFinding = {
  /**
   * Machine-readable compatibility change or evidence gap.
   */
  kind: string;
  path?: string;
  method?: string;
  response_status?: string;
  /**
   * Response media type or range the finding applies to.
   */
  media_type?: string;
  /**
   * JSON pointer into a request or response headers. Response schema locations use dotted paths.
   */
  location?: string;
  side?: 'baseline' | 'target';
  before?: (string | boolean);
  after?: (string | boolean);
};

