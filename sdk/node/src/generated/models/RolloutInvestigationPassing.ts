/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Passing result for the predecessor on the same GET path before cutover.
 */
export type RolloutInvestigationPassing = {
  deployment_id: string;
  http_status: number;
  checked_at: string;
  /**
   * Authenticated release diff for the predecessor and failed candidate.
   */
  diff_path: string;
};

