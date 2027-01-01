/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxBrowserProfileRef } from './SandboxBrowserProfileRef.js';
import type { SandboxBrowserRequestRule } from './SandboxBrowserRequestRule.js';
import type { SandboxCredential } from './SandboxCredential.js';
import type { SandboxNetwork } from './SandboxNetwork.js';
/**
 * A goal, a start page and the browser session to open for the run.
 */
export type SandboxBrowserRunRequest = {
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
  start_url?: string;
  browser_profile?: SandboxBrowserProfileRef;
  network?: SandboxNetwork;
  device?: string;
  locale?: string;
  timezone?: string;
  request_rules?: Array<SandboxBrowserRequestRule>;
  block_resource_types?: Array<string>;
  record?: boolean;
  signed_requests?: boolean;
  lifetime_s?: number;
  labels?: Record<string, string>;
  credentials?: Array<SandboxCredential>;
};

