/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionRepairPatchRun } from './PromotionRepairPatchRun.js';
import type { RepairSubmissionFile } from './RepairSubmissionFile.js';
import type { RepairSubmissionReport } from './RepairSubmissionReport.js';
/**
 * The stored repair review and GitHub draft publication receipt.
 */
export type PromotionRepairSubmission = (RepairSubmissionReport & {
  app: string;
  promotion_attempt_id: string;
  review_id: string;
  repository: string;
  base_branch: string;
  base_commit: string;
  path: string;
  compare_url?: string;
  files: Array<RepairSubmissionFile>;
  files_truncated?: boolean;
  /**
   * Gregale will create the branch after approval.
   */
  publish_branch?: boolean;
  /**
   * The retained verified diff for a Gregale-managed branch.
   */
  patch?: string;
  /**
   * The saved GitHub repair can be revalidated.
   */
  can_revalidate?: boolean;
  revalidation?: PromotionRepairPatchRun;
  status: 'review' | 'publication_pending' | 'draft_registered';
  pr_number?: number;
  pull_request_url?: string;
});

