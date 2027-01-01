/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxBrowserProfileRef } from './SandboxBrowserProfileRef.js';
import type { SandboxCredential } from './SandboxCredential.js';
import type { SandboxNetwork } from './SandboxNetwork.js';
/**
 * A goal and the desktop session to open for the run.
 */
export type SandboxDesktopOneCallRunRequest = {
  goal: string;
  integration_id: string;
  model: string;
  schema?: any;
  max_steps?: number;
  view?: string;
  confirm?: string;
  recipe?: string;
  inputs?: Record<string, string>;
  skip_answer?: boolean;
  resolution?: string;
  desktop_profile?: SandboxBrowserProfileRef;
  network?: SandboxNetwork;
  locale?: string;
  timezone?: string;
  ram_mb?: number;
  record?: boolean;
  lifetime_s?: number;
  labels?: Record<string, string>;
  snapshot_id?: string;
  files?: Array<string>;
  credentials?: Array<SandboxCredential>;
};

