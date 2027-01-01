/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgent } from './HostedAgent.js';
/**
 * A page of hosted agents by name. Pass next_after as after to read the next page.
 */
export type HostedAgentList = {
  items: Array<HostedAgent>;
  next_after?: string;
};

