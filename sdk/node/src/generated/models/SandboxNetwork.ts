/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxEgressPolicy } from './SandboxEgressPolicy.js';
/**
 * What a sandbox session can reach on the internet.
 */
export type SandboxNetwork = {
  mode: string;
  policy?: string;
  allow?: Array<string>;
  deny?: Array<string>;
  enforcement?: string;
  reported?: SandboxEgressPolicy;
  egress_proxy?: string;
  static_egress?: string;
};

