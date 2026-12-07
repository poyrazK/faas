/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A release transition or observation boundary recorded for the timeline.
 */
export type PostgresPromotionTimelineEvent = {
  at: string;
  kind: string;
  source: 'promotion' | 'comparison' | 'compute_activity';
  phase: 'before' | 'rollout' | 'after' | 'outside';
  /**
   * Inferred compute-start trigger from activity history.
   */
  likely_cause?: string;
};

