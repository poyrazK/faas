/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Starts an event history import.
 */
export type StartInsightImportRequest = {
  /**
   * SHA-256 of the imported files.
   */
  fingerprint: string;
  /**
   * SHA-256 of how the client reads the files.
   */
  settings: string;
  name: string;
  from?: string;
  until?: string;
};

