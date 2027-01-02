/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A goal for a model to work through in an open sandbox session, and the model integration that pays for it.
 */
export type SandboxDesktopRunRequest = {
  goal?: string;
  integration_id: string;
  model: string;
  schema?: any;
  max_steps?: number;
  view?: string;
  confirm?: string;
  recipe?: string;
  inputs?: Record<string, string>;
  skip_answer?: boolean;
};

