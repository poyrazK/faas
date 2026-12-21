/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { OutboundAIRoute } from './OutboundAIRoute.js';
/**
 * The account's AI routes.
 */
export type OutboundAIRouteList = {
  comparison_enabled?: boolean;
  task_rollouts_enabled?: boolean;
  task_outcomes_enabled?: boolean;
  items: Array<OutboundAIRoute>;
};

