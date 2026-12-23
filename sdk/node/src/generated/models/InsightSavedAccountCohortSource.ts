/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFixValidationCohortSource } from './InsightFixValidationCohortSource.js';
import type { InsightRetentionFollowUpCohortSource } from './InsightRetentionFollowUpCohortSource.js';
import type { InsightSavedAccountCohortFunnel } from './InsightSavedAccountCohortFunnel.js';
/**
 * Insight saved account cohort source.
 */
export type InsightSavedAccountCohortSource = {
  funnel: InsightSavedAccountCohortFunnel;
  funnel_name?: string;
  /**
   * One-based funnel step or zero for a retention follow-up.
   */
  step: number;
  /**
   * Following funnel event when applicable.
   */
  event: string | null;
  fix_validation?: InsightFixValidationCohortSource;
  retention_follow_up?: InsightRetentionFollowUpCohortSource;
};

