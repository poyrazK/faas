/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailDomain } from './EmailDomain.js';
/**
 * One page of sending domains.
 */
export type ListEmailDomainsResponse = {
  domains: Array<EmailDomain>;
  /**
   * Cursor for the next page; pass it as after.
   */
  next?: string;
};

