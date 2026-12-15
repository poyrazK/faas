/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AgentConnectionPauseView } from './AgentConnectionPauseView.js';
import type { AgentLimitValue } from './AgentLimitValue.js';
/**
 * An agent connection's limits: open sandboxes, writes a minute, the failure breaker and any pause.
 */
export type AgentConnectionLimitsResponse = {
  key_id: string;
  sandboxes: AgentLimitValue;
  run_sandboxes: AgentLimitValue;
  writes_per_minute: AgentLimitValue;
  /**
   * Failed writes in a row that pause the connection's writes.
   */
  failure_threshold: number;
  /**
   * How long such a pause lasts.
   */
  pause_seconds: number;
  pause?: AgentConnectionPauseView;
};

