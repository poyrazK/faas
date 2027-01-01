/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The app's automatic issue capture setting. Absent from an issue list when the account cannot use automatic capture.
 */
export type IssueAutomaticCapture = {
  /**
   * Absent when the owner never chose, which means off.
   */
  setting?: 'auto' | 'off';
  /**
   * True when nobody chose a setting and this page has an open HTTP 5xx issue, whose exception and stack trace automatic capture could have recorded.
   */
  suggested: boolean;
};

