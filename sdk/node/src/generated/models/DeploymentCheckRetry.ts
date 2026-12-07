/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The reviewed retry or accepted retry receipt for an exact staged check.
 */
export type DeploymentCheckRetry = {
  retry_id: string;
  app: string;
  deployment_id: string;
  policy_revision: number;
  selector: string;
  repository: string;
  commit_sha: string;
  run_id: string;
  job_id: string;
  attempt: number;
  run_url: string;
  status: 'planned' | 'outcome_unknown' | 'accepted' | 'attempt_observed' | 'rejected';
  /**
   * Time until which a planned retry can be applied. Claimed receipts remain readable.
   */
  expires_at: string;
  observed_attempt?: number;
  attempt_url?: string;
  reason?: string;
};

