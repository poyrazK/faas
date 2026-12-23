/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One archived log line the instance wrote before a runtime failure.
 */
export type IssueRuntimeLogLine = {
  at: string;
  stream: 'stdout' | 'stderr';
  /**
   * Redacted and capped at 1 KiB, like an exception message.
   */
  line: string;
};

