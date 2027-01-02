/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentToolCondition } from './HostedAgentToolCondition.js';
/**
 * Changes the mode of a tool's calls whose arguments meet every condition.
 */
export type HostedAgentToolRule = {
  tool: string;
  when: Array<HostedAgentToolCondition>;
  mode: string;
  reason?: string;
};

