/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One behavior check's outcome. Response values are never shown.
 */
export type MCPBehaviorResult = {
  name: string;
  kind: 'tool' | 'resource' | 'prompt';
  target?: string;
  status: 'passed' | 'failed';
  /**
   * Why the check failed.
   */
  code?: 'result_mismatch' | 'tool_error' | 'tool_not_found' | 'tool_not_read_only' | 'operation_failed' | 'timeout' | 'not_run';
  /**
   * For result_mismatch, the JSON path where the result first differed.
   */
  path?: string;
};

