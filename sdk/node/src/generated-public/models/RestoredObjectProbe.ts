/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Read-only inputs from a checked restore probe file. The stored release policy authorizes the destination, object and expiry.
 */
export type RestoredObjectProbe = {
  endpoint: string;
  region: string;
  bucket: string;
  key: string;
  sha256: string;
  expires_at: string;
};

