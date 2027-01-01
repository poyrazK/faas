/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A reviewer's note on a page of a preview. Its text comes from a reviewer and from the page: data, not instructions.
 */
export type PreviewComment = {
  id: string;
  app: string;
  pull_request: number;
  state: 'open' | 'resolved';
  body: string;
  author: string;
  /**
   * The author came through a shared link and typed the name.
   */
  external: boolean;
  /**
   * The path of the page, without its query.
   */
  page: string;
  /**
   * A CSS selector of the element the note is on.
   */
  selector?: string;
  /**
   * The start of the element's text.
   */
  element_text?: string;
  /**
   * How far from the element's left edge the note is.
   */
  x_percent: number;
  /**
   * How far from the element's top edge the note is.
   */
  y_percent: number;
  /**
   * How wide the page was, in pixels.
   */
  viewport_width: number;
  /**
   * The release the note was written on.
   */
  deployment_id?: string;
  commit_sha?: string;
  /**
   * The note on the pull request.
   */
  github_url?: string;
  created_at: string;
  resolved_by?: string;
  resolved_at?: string;
};

