/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RepairSubmissionFile } from './RepairSubmissionFile.js';
import type { RepairSubmissionReport } from './RepairSubmissionReport.js';
export type PromotionRepairSubmission = (RepairSubmissionReport & {
  app: string;
  promotion_attempt_id: string;
  review_id: string;
  repository: string;
  base_branch: string;
  base_commit: string;
  path: string;
  compare_url: string;
  files: Array<RepairSubmissionFile>;
  files_truncated?: boolean;
  status: 'review' | 'publication_pending' | 'draft_registered';
  pr_number?: number;
  pull_request_url?: string;
});

