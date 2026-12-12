/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailDNSRecord } from './EmailDNSRecord.js';
/**
 * A sending domain. Status is pending until verified, then verified or disabled.
 */
export type EmailDomain = {
  id: string;
  name: string;
  status: 'pending' | 'verified' | 'disabled';
  authorization_state?: string;
  created_at: string;
  last_verified_at?: string;
  records?: Array<EmailDNSRecord>;
  /**
   * The account's Gregale test domain; sends only to the account's own verified address.
   */
  test?: boolean;
};

