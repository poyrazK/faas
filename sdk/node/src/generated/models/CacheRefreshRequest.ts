/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A request to refresh public responses or restore the previous response snapshot.
 */
export type CacheRefreshRequest = {
  /**
   * Undo this confirmed publish. Omit all other fields.
   */
  undo_receipt_id?: string;
  /**
   * Keep one eligible previous verified snapshot for undo. Requires expected_release_id.
   */
  retain_previous?: boolean;
  /**
   * Exact verified hostname attached to this app. Defaults to its Gregale hostname.
   */
  host?: string;
  /**
   * Allow this publish to wake a parked app.
   */
  allow_wake?: boolean;
  /**
   * Optional case-sensitive release ID. Every response must return this ID in one X-Content-Version header. Use visible ASCII without commas or spaces.
   */
  expected_release_id?: string;
  /**
   * Additional rules for distinct exact GET paths on the same app and hostname.
   */
  additional_rule_ids?: Array<string>;
};

