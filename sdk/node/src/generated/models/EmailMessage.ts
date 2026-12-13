/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailRecipient } from './EmailRecipient.js';
/**
 * A sent message and its recipients.
 */
export type EmailMessage = {
  id: string;
  domain_id: string;
  created_at: string;
  recipients: Array<EmailRecipient>;
};

