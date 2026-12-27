/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One commit of a release.
 */
export type ReleaseNotesCommit = {
  sha: string;
  subject: string;
  /**
   * GitHub login or commit author name; never an email address.
   */
  author?: string;
  url: string;
  pull_request?: number;
};

