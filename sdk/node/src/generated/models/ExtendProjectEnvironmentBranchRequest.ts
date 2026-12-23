/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Moves a branch's expiry.
 */
export type ExtendProjectEnvironmentBranchRequest = {
  /**
   * The time from now the branch lives, such as 48h; on the Free plan at most 24h. Empty takes the default (168h), or the rest of the branch's lifetime if that is shorter.
   */
  ttl?: string;
};

