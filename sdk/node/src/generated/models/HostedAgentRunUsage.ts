/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What a hosted run has used so far. Only reading one run returns it.
 */
export type HostedAgentRunUsage = {
  model_spend_millicents: number;
  /**
   * The run's model spend cap, once it is running.
   */
  model_budget_millicents?: number;
  model_calls: number;
  /**
   * Model calls that Gregale refused, such as over a daily limit. Absent when there are none.
   */
  refused_model_calls?: number;
  tool_calls: number;
  refused_tool_calls: number;
  boot_ms?: number;
  /**
   * Set once the run's VM has stopped.
   */
  peak_memory_mb?: number;
};

