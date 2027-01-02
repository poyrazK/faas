/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The port to expose and who can reach it.
 */
export type ExposeSandboxPortRequest = {
  port: number;
  visibility?: string;
  tcp?: boolean;
  allowed_ips?: Array<string>;
  hostname?: string;
};

