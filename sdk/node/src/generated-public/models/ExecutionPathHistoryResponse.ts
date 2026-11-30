/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ExecutionPathHistoryWindow } from './ExecutionPathHistoryWindow.js';
/**
 * How an app's requests were served (warm, restored or booted) over two windows.
 */
export type ExecutionPathHistoryResponse = {
  from: string;
  until: string;
  /**
   * First hour in this response with recorded execution-path data.
   */
  first_observed_hour?: string;
  budget_ms: number;
  hours: Array<ExecutionPathHistoryWindow>;
  previous: ExecutionPathHistoryWindow;
  current: ExecutionPathHistoryWindow;
};

