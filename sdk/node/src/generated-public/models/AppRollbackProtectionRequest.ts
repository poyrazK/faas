/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The deployment to protect and how long to retain its rollback artifacts.
 */
export type AppRollbackProtectionRequest = {
  /**
   * Deployment UUID or vN revision.
   */
  target_deployment_id: string;
  ttl_seconds: number;
};

