/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailMessage } from './EmailMessage.js';
/**
 * One page of the message log, newest first.
 */
export type ListEmailMessagesResponse = {
  messages: Array<EmailMessage>;
  /**
   * Cursor for the next page of messages; pass it as after.
   */
  next?: string;
};

