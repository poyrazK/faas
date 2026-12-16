/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SendEmailRequest } from './SendEmailRequest.js';
/**
 * One message of a batch, with its own idempotency key.
 */
export type SendEmailBatchItem = (SendEmailRequest & {
  /**
   * Unique within the batch; a retry with the same key returns the first message.
   */
  idempotency_key: string;
});

