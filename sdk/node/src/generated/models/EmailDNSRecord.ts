/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A DNS record to publish for a sending domain.
 */
export type EmailDNSRecord = {
  name: string;
  type: 'TXT' | 'CNAME' | 'MX';
  value: string;
  /**
   * Recommended but not checked by verification.
   */
  optional?: boolean;
};

