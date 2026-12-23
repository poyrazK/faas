/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One message and the workflow run that answers it.
 */
export type WorkflowAgentTurn = {
  runId: string;
  retryOf?: string;
  message: string;
  status: string;
  text?: string;
  stopReason?: string;
};

