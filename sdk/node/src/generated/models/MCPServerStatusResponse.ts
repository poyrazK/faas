/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPServerStatusWindow } from './MCPServerStatusWindow.js';
/**
 * A sold MCP server's status from its consumers' real calls over UTC days.
 */
export type MCPServerStatusResponse = {
  app: string;
  generated_at: string;
  days: number;
  window: MCPServerStatusWindow;
  by_day: Array<MCPServerStatusWindow>;
};

