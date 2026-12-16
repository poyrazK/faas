/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One of an agent connection's limits.
 */
export type AgentLimitValue = {
  /**
   * The limit in force.
   */
  value: number;
  /**
   * The plan's default.
   */
  default: number;
  /**
   * The most a person may set on this plan.
   */
  max: number;
  /**
   * The connection's own setting; absent when it uses the default.
   */
  own?: number;
};

