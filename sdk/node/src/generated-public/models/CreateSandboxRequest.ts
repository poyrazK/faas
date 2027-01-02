/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ExposeSandboxPortRequest } from './ExposeSandboxPortRequest.js';
import type { ImageRunRegistryAuth } from './ImageRunRegistryAuth.js';
import type { SandboxBrowserProfileRef } from './SandboxBrowserProfileRef.js';
import type { SandboxBrowserRequestRule } from './SandboxBrowserRequestRule.js';
import type { SandboxCredential } from './SandboxCredential.js';
import type { SandboxGeolocation } from './SandboxGeolocation.js';
import type { SandboxNetwork } from './SandboxNetwork.js';
import type { SandboxRegistryCredentials } from './SandboxRegistryCredentials.js';
import type { SandboxViewport } from './SandboxViewport.js';
/**
 * The settings of a new sandbox session. Name one of preset, image or template. Omitted settings use the plan's defaults.
 */
export type CreateSandboxRequest = {
  preset?: string;
  name?: string;
  get_or_create?: boolean;
  kind?: string;
  ram_mb?: number;
  tenant?: string;
  cli_app?: string;
  identity?: string;
  network?: SandboxNetwork;
  idle_timeout_s?: number;
  lifetime_s?: number;
  paused_retention_s?: number;
  labels?: Record<string, string>;
  snapshot_id?: string;
  ports?: Array<ExposeSandboxPortRequest>;
  image?: string;
  template?: string;
  browser?: boolean;
  resolution?: string;
  browser_profile?: SandboxBrowserProfileRef;
  desktop_profile?: SandboxBrowserProfileRef;
  record?: boolean;
  max_actions?: number;
  locale?: string;
  timezone?: string;
  geolocation?: SandboxGeolocation;
  device?: string;
  viewport?: SandboxViewport;
  user_agent?: string;
  capture_bodies?: boolean;
  allow_payment_frames?: boolean;
  signed_requests?: boolean;
  dialogs?: string;
  request_rules?: Array<SandboxBrowserRequestRule>;
  block_resource_types?: Array<string>;
  pull?: string;
  registry_auth?: ImageRunRegistryAuth;
  vcpu?: number;
  volume_gb?: number;
  credentials?: Array<SandboxCredential>;
  docker?: boolean;
  registry_credentials?: SandboxRegistryCredentials;
};

