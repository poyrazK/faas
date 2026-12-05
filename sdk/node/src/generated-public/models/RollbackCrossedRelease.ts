/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A release command included in rollback impact. Code-only rollback leaves its database changes in place. A managed database restore can roll back past it.
 */
export type RollbackCrossedRelease = {
  deployment_id: string;
  /**
   * The deployment's vN revision.
   */
  revision?: number;
  /**
   * The release task's status. A failed release may still have committed changes.
   */
  status: string;
  started_at: string;
};

