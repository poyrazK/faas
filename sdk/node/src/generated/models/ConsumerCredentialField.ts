/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An upstream credential an app's consumers supply.
 */
export type ConsumerCredentialField = {
  /**
   * Field name; also the header suffix (Gregale-Credential-<Name>) in header delivery. `ticket` is reserved.
   */
  name: string;
  /**
   * What the hosted page shows the consumer for this field.
   */
  label: string;
  /**
   * An https link explaining where a consumer gets the value.
   */
  help_url?: string;
  /**
   * An optional RE2 pattern every value must match.
   */
  pattern?: string;
  /**
   * Whether the gateway refuses a call before waking the app when the consumer has not set it.
   */
  required: boolean;
  /**
   * header sends the value as a request header; fetch lets the app read it from the in-VM endpoint with the request's ticket.
   */
  delivery: 'header' | 'fetch';
  created_at?: string;
  updated_at?: string;
  /**
   * How many consumers have set a value for the field.
   */
  set_count?: number;
};

