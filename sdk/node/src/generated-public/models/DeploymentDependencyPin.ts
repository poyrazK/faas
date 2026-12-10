/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A dependency deployment captured at admission; it never follows a later deployment.
 */
export type DeploymentDependencyPin = {
  service: string;
  app_id: string;
  deployment_id: string;
  /**
   * Absent for a dependency that must serve. image (build gates only, ADR-20261209221722): the build reads that deployment's built image and waits only for its build to succeed.
   */
  kind?: 'image';
};

