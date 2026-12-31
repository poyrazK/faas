/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EdgeWAFFieldExclusion } from './EdgeWAFFieldExclusion.js';
/**
 * CRS rule IDs and field exclusions to add to and remove from a kind=waf rule's exclude_rule_ids and exclude_fields.
 */
export type EdgeWAFExclusionsRequest = {
  add?: Array<number>;
  remove?: Array<number>;
  add_fields?: Array<EdgeWAFFieldExclusion>;
  remove_fields?: Array<EdgeWAFFieldExclusion>;
};

