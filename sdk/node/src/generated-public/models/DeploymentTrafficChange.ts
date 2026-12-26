/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The moment one deployment of an app took all of the environment's traffic from a different deployment.
 */
export type DeploymentTrafficChange = {
  id: string;
  /**
   * Slug of the deployed app.
   */
  app: string;
  deployment_id: string;
  /**
   * Absent once the deployment is deleted.
   */
  revision?: number;
  previous_deployment_id: string;
  /**
   * Absent once the previous deployment is deleted.
   */
  previous_revision?: number;
  /**
   * When a canary began; both versions served from then until started_at.
   */
  rollout_started_at?: string;
  /**
   * When the deployment got all the traffic.
   */
  started_at: string;
  /**
   * When it stopped getting all the traffic.
   */
  ended_at?: string;
};

