/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The reviewed digest and options for admitting a backup refresh batch.
 */
export type StartProjectEnvironmentBackupBatchRequest = {
  plan_digest: string;
  /**
   * Whether the reviewed plan included at-risk backup selection.
   */
  include_at_risk?: boolean;
};

