/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxBrowserRequestRule } from './SandboxBrowserRequestRule.js';
import type { SandboxCredentialView } from './SandboxCredentialView.js';
import type { SandboxGeolocation } from './SandboxGeolocation.js';
import type { SandboxNetwork } from './SandboxNetwork.js';
import type { SandboxOutcome } from './SandboxOutcome.js';
import type { SandboxViewport } from './SandboxViewport.js';
/**
 * A sandbox session. Create requests and single reads of a live session include a short-lived session token.
 */
export type Sandbox = {
  id: string;
  name?: string;
  reused?: boolean;
  state: 'queued' | 'starting' | 'ready' | 'frozen' | 'pausing' | 'paused' | 'resuming' | 'closed' | 'expired' | 'failed';
  kind: string;
  preset: string;
  ram_mb: number;
  network: SandboxNetwork;
  tenant?: string;
  idle_timeout_s: number;
  expires_at: string;
  paused_retention_s?: number;
  labels: Record<string, string>;
  outcome?: SandboxOutcome;
  ended_in_error?: boolean;
  close_requested_at?: string;
  created_at: string;
  updated_at: string;
  closed_at?: string;
  token?: string;
  token_expires_at?: string;
  identity?: string;
  snapshot_id?: string;
  image?: string;
  template?: string;
  browser?: boolean;
  resolution?: string;
  vcpu?: number;
  volume_gb?: number;
  pause_requested_at?: string;
  resume_requested_at?: string;
  paused_at?: string;
  durability?: string;
  pause_mode?: string;
  resumed_cold?: boolean;
  forked_from?: string;
  created_by_key_id?: string;
  stored_bytes?: number;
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
  credentials?: Array<SandboxCredentialView>;
  docker?: boolean;
  record?: boolean;
  max_actions?: number;
};

