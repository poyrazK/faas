/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Whether a finished run can be continued. Absent when its agent version does not set `keep_workspace`.
 */
export type HostedAgentRunWorkspace = {
  status: 'kept' | 'not_kept' | 'expired';
  /**
   * Why the files were not kept, such as `too_large`.
   */
  reason?: string;
  /**
   * Compressed size of the kept files.
   */
  bytes?: number;
  /**
   * The harness's conversation was kept, so a follow-up run resumes it.
   */
  session?: boolean;
  /**
   * When the kept files are deleted.
   */
  expires_at?: string;
};

