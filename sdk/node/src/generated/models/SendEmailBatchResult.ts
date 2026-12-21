/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailMessage } from './EmailMessage.js';
import type { Problem } from './Problem.js';
/**
 * One message's outcome; exactly one of message and error is set.
 */
export type SendEmailBatchResult = {
  message?: EmailMessage;
  error?: Problem;
};

