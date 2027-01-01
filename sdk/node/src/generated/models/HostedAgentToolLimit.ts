/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentToolSum } from './HostedAgentToolSum.js';
/**
 * Bounds the calls of one tool in a run, or the sum of one of its number arguments.
 */
export type HostedAgentToolLimit = {
  tool: string;
  calls?: number;
  sum?: HostedAgentToolSum;
  over?: string;
  reason?: string;
};

