/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserCheck } from './PreviewBrowserCheck.js';
/**
 * The original and replacement browser runs for a preview fix.
 */
export type PreviewBrowserFixComparison = {
  preview: string;
  outcome: 'pending' | 'verified' | 'still_failing' | 'check_changed' | 'check_unverified';
  detail: string;
  before: PreviewBrowserCheck;
  after?: PreviewBrowserCheck;
  recheck: {
    failed_browser_check_id: string;
    fix_commit_sha?: string;
    fix_browser_check_id?: string;
  };
  comparison_url?: string;
};

