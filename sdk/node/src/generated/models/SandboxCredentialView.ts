/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxCredentialRule } from './SandboxCredentialRule.js';
/**
 * A credential of a sandbox session, without its value.
 */
export type SandboxCredentialView = {
  use?: string;
  env?: string;
  name?: string;
  totp?: boolean;
  hosts: Array<string>;
  headers?: Array<string>;
  query?: Array<string>;
  placeholder?: string;
  allow?: Array<SandboxCredentialRule>;
  integration?: string;
  url?: string;
  registry?: string;
  source: string;
};

