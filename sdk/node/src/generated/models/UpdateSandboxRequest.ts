/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * New timeouts for a live sandbox session, or a new disk size or retention for a persistent one.
 */
export type UpdateSandboxRequest = {
  idle_timeout_s?: number;
  lifetime_s?: number;
  volume_gb?: number;
  paused_retention_s?: number;
};

