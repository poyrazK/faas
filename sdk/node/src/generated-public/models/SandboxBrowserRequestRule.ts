/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Blocks, redirects, answers or changes the browser requests it matches.
 */
export type SandboxBrowserRequestRule = {
  id: string;
  url?: string;
  resource_types?: Array<string>;
  methods?: Array<string>;
  action: string;
  set_headers?: Record<string, string>;
  remove_headers?: Array<string>;
  redirect_url?: string;
  status?: number;
  headers?: Record<string, string>;
  body?: string;
  body_base64?: string;
  body_path?: string;
};

