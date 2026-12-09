/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Suggested review or verification. Reading the action has no side effects.
 */
export type ReleaseNextAction = {
  kind: 'open_staging_check' | 'review_approval' | 'review_promotion' | 'resume_production_verification' | 'review_rollback' | 'verify_restored_predecessor' | 'follow_comparison_repair';
  message: string;
  url?: string;
  target_deployment_id?: string;
  expected_current_deployment_id?: string;
};

