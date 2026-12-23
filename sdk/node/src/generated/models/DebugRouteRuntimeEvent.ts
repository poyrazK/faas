/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Terminal scheduler observation for an instance in the route sample. Excludes the event body.
 */
export type DebugRouteRuntimeEvent = {
  at: string;
  kind: 'instances.workload_oom_failed' | 'instances.liveness_failed';
  app_id: string;
  deployment_id: string;
  instance_id: string;
  peak_mb?: number;
  plan_mb?: number;
};

