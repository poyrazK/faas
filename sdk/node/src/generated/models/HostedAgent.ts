/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentVersion } from './HostedAgentVersion.js';
/**
 * A hosted agent. Single reads include its latest version.
 */
export type HostedAgent = {
  id: string;
  name: string;
  description?: string;
  latest_version: number;
  version?: HostedAgentVersion;
  created_at: string;
  updated_at: string;
  app_id?: string;
};

