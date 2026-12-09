/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserCheck } from './PreviewBrowserCheck.js';
import type { PreviewBrowserSetup } from './PreviewBrowserSetup.js';
import type { PreviewEnvironmentDiagnosis } from './PreviewEnvironmentDiagnosis.js';
import type { PreviewEnvironmentMemberResponse } from './PreviewEnvironmentMemberResponse.js';
import type { PreviewFeedback } from './PreviewFeedback.js';
import type { PreviewReproductionPlan } from './PreviewReproductionPlan.js';
/**
 * Aggregate current-head readiness for a recorded GitHub PR preview workload set.
 */
export type PreviewEnvironmentStatusResponse = {
  /**
   * Root preview slug, empty in a non-root workload view.
   */
  root_slug: string;
  repo_full_name: string;
  pr_number: number;
  commit_sha: string;
  phase: 'building' | 'live' | 'failed' | 'closed';
  ready: boolean;
  summary: string;
  live_workloads: number;
  total_workloads: number;
  members: Array<PreviewEnvironmentMemberResponse>;
  diagnosis?: PreviewEnvironmentDiagnosis;
  reproduction?: PreviewReproductionPlan;
  feedback?: PreviewFeedback;
  /**
   * Preview readiness requires a passing browser check.
   */
  browser_check_required?: boolean;
  browser_check?: PreviewBrowserCheck;
  browser_check_setup?: PreviewBrowserSetup;
};

