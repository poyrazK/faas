/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConsumerCredentialStatus } from './ConsumerCredentialStatus.js';
/**
 * A consumer's credential fields and whether each is set.
 */
export type ConsumerCredentialsResponse = {
  credentials: Array<ConsumerCredentialStatus>;
  /**
   * A short-lived signed link to the hosted page. Only on the consumer-key read.
   */
  setup_url?: string;
};

