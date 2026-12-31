/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { IssueBrowserActivity } from './IssueBrowserActivity.js';
/**
 * One error of a web page.
 */
export type IssueBrowserEvent = {
  event_id: string;
  occurred_at: string;
  exception_type: string;
  message: string;
  stack_trace?: string;
  /**
   * Path of the page; a query string or fragment is removed.
   */
  page?: string;
  /**
   * The app's deployment that built the page.
   */
  deployment_id?: string;
  /**
   * Opaque ID of your user, kept to 128 bytes.
   */
  user_id?: string;
  /**
   * The same allowed keys as an issue event.
   */
  tags?: Record<string, string>;
  activity?: Array<IssueBrowserActivity>;
};

