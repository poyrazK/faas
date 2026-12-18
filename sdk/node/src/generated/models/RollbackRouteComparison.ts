/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RollbackComparisonWindow } from './RollbackComparisonWindow.js';
/**
 * Paired observations for an exact monitored HTTP method and route.
 */
export type RollbackRouteComparison = {
  method: string;
  path: string;
  windows: Array<RollbackComparisonWindow>;
};

