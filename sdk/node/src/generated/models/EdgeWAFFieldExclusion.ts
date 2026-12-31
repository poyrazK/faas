/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Leaves one CRS rule out of scoring when all it matched in a request is one field. The rule still scores every other field and path.
 */
export type EdgeWAFFieldExclusion = {
  rule_id: number;
  /**
   * The field as detections name it in waf_locations, such as ARGS:json.body, REQUEST_HEADERS:x-api-version or REQUEST_COOKIES:prefs. ARGS covers query and body arguments. A * segment stands for an array index.
   */
  field: string;
  /**
   * Exact decoded request path, or omitted for every path the rule covers. An {id} segment stands for a number, UUID or other id. A trailing slash is ignored.
   */
  path?: string;
};

