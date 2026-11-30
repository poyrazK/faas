/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Which rule a test delivery samples (ADR-20261130140000); both default to the webhook's first rule and its first operation.
 */
export type DataAPIChangeWebhookTestRequest = {
  /**
   * SCHEMA.TABLE of one of the webhook's rules.
   */
  table?: string;
  op?: 'insert' | 'update' | 'delete';
};

