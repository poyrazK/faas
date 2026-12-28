/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DocsFeedbackItem } from './DocsFeedbackItem.js';
/**
 * Docs reports, newest first. truncated means the limit was reached.
 */
export type DocsFeedbackList = {
  items: Array<DocsFeedbackItem>;
  truncated: boolean;
};

