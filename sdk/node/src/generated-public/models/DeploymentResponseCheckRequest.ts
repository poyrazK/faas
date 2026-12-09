/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Explicit identity and one path to check. Named scopes require project_id and environment_id.
 */
export type DeploymentResponseCheckRequest = {
  app_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  /**
   * App-relative path with optional query. Fragments and control characters are excluded.
   */
  path: string;
  /**
   * Preview inspection method. The standard deployment check uses GET with this property omitted.
   */
  method?: 'GET' | 'HEAD';
  /**
   * Include gateway trace evidence when the preview inspection operation supports tracing.
   */
  trace?: boolean;
};

