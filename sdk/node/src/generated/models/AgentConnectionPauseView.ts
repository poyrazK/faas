/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A pause the failure breaker started. It names the last failed write, never its body.
 */
export type AgentConnectionPauseView = {
  paused_at: string;
  paused_until: string;
  /**
   * Failed writes in a row that started the pause.
   */
  failures: number;
  last_method: string;
  last_path: string;
  last_status: number;
};

