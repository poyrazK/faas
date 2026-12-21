/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion, from_incident, or from_comparison.
 */
export type ProductionRepairVerificationTarget = {
  from_promotion?: string;
  from_incident?: string;
  from_comparison?: string;
  /**
   * Start the comparison repair at 1 percent and require its original GET before advancing.
   */
  rollout?: 'balanced';
  /**
   * Required for a comparison repair or a queued failed-promotion repair.
   */
  preview_deployment_id?: string;
  pr_number: number;
  fix_commit_sha: string;
};

