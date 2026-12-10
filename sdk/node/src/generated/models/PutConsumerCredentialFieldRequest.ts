/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Declares or changes one upstream credential field.
 */
export type PutConsumerCredentialFieldRequest = {
  label: string;
  help_url?: string;
  pattern?: string;
  /**
   * Whether consumers must set the field; defaults to true.
   */
  required?: boolean;
  /**
   * How the app receives the value; defaults to header.
   */
  delivery?: 'header' | 'fetch';
};

