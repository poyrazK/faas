/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An exposed sandbox port and its preview URL. A single read of a private port includes a short-lived preview token.
 */
export type SandboxPort = {
  port: number;
  visibility: string;
  url: string;
  created_at: string;
  preview_token?: string;
  preview_token_expires_at?: string;
  tcp_public_port?: number;
  tcp_address?: string;
  allowed_ips?: Array<string>;
  hostname?: string;
  custom_urls?: Array<string>;
};

