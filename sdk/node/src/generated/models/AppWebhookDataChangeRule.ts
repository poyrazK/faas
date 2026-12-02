/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One table's changes. Ops omitted matches every operation.
 */
export type AppWebhookDataChangeRule = {
  /**
   * SCHEMA.TABLE, for example api.orders.
   */
  table: string;
  /**
   * Operations to receive; omit for all.
   */
  ops?: Array<'insert' | 'update' | 'delete'>;
  /**
   * Updates are delivered only when one of these columns changed; inserts and deletes are unaffected.
   */
  changed?: Array<string>;
  /**
   * Column values the row must hold: the new row for inserts and updates, the old row for deletes. Numbers compare by value; a row the event left out (keys-only payloads, truncated rows) matches none.
   */
  when?: Record<string, string | number | boolean | null>;
};

