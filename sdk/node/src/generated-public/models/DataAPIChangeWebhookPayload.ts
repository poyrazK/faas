/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Payload of a data_api.change webhook delivery, the change event the Data API published. Delivery is at least once; deduplicate by id.
 */
export type DataAPIChangeWebhookPayload = {
  /**
   * Stable change event ID.
   */
  id: string;
  /**
   * Change webhook event type containing the schema, table, and row operation.
   */
  type: string;
  time?: string;
  /**
   * The change: schema, table, op, key, new, old, changed, sequence and txid.
   */
  data: any;
  /**
   * Set on a sample delivery from data-change-test; it describes no real change.
   */
  test?: boolean;
};

