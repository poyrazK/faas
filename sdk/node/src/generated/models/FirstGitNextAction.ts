/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Use the parent operation_id with the indicated tool and flags. For approved activation also pass activation.review_token as activation_review. Actions confer no permissions.
 */
export type FirstGitNextAction = {
  id: string;
  label: string;
  actor: string;
  tool?: string;
  arguments?: Record<string, boolean>;
  requires_approval: boolean;
  traffic_effect: string;
  deployment_id?: string;
  expires_at?: string;
};

