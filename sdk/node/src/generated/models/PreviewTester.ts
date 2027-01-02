/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewTesterLogin } from './PreviewTesterLogin.js';
/**
 * The saved settings of an agent that tests previews.
 */
export type PreviewTester = {
  app: string;
  enabled: boolean;
  integration_id?: string;
  model?: string;
  tasks: Array<string>;
  automatic: 'off' | 'pull_request' | 'push';
  max_steps?: number;
  logins?: Array<PreviewTesterLogin>;
  updated_by?: string;
  updated_at?: string;
};

