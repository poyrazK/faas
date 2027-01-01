/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Opens a preview with its comments. Everyone who has the address can use it.
 */
export type PreviewCommentLink = {
  url: string;
  pull_request: number;
  /**
   * The release the link opens.
   */
  deployment_id: string;
  commit_sha?: string;
  /**
   * Each reviewer types a name.
   */
  external: boolean;
  /**
   * The name comments appear under; absent on an external link.
   */
  author?: string;
  expires_at: string;
};

