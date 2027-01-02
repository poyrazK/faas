/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One kind of request a credential allows. Every part that is set must match.
 */
export type SandboxCredentialRule = {
  methods?: Array<string>;
  paths?: Array<string>;
  query?: Record<string, string>;
  headers?: Record<string, string>;
};

