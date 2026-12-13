/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One message. Text and HTML together are at most 256 KiB.
 */
export type SendEmailRequest = {
  /**
   * Sender address on a verified domain; a display name is allowed.
   */
  from: string;
  to: Array<string>;
  subject: string;
  text: string;
  html?: string;
  headers?: Record<string, string>;
};

