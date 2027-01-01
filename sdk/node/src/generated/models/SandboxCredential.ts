/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxCredentialRule } from './SandboxCredentialRule.js';
import type { SandboxCredentialSecret } from './SandboxCredentialSecret.js';
/**
 * A secret a sandbox session can use without seeing it. Supply it with a secret reference or a value.
 */
export type SandboxCredential = {
  use?: string;
  env?: string;
  name?: string;
  totp?: boolean;
  hosts?: Array<string>;
  secret?: SandboxCredentialSecret;
  value?: string;
  headers?: Array<string>;
  query?: Array<string>;
  allow?: Array<SandboxCredentialRule>;
  integration?: string;
  url?: string;
};

