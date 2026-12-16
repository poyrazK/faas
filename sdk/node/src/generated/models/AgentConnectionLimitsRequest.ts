/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Changes an agent connection's limits: a field left out keeps its setting, null returns it to the plan's default.
 */
export type AgentConnectionLimitsRequest = {
  /**
   * Open sandbox sessions the agent may hold.
   */
  sandboxes?: number | null;
  /**
   * Open sandbox sessions one keyless CI run may hold; at most sandboxes.
   */
  run_sandboxes?: number | null;
  /**
   * Writes (POST, PUT, PATCH, DELETE) a minute.
   */
  writes_per_minute?: number | null;
  /**
   * Return every limit to the plan's default; send no limit with it.
   */
  default?: boolean;
  /**
   * End a pause the failure breaker started.
   */
  resume?: boolean;
};

