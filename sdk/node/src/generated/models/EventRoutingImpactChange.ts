/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A change in match counts for one source and event-type pattern.
 */
export type EventRoutingImpactChange = {
  source: string;
  type: string;
  active_matches: number;
  proposed_matches: number;
  /**
   * Nonmatch reasons on the side with fewer matches, or a subscription addition or removal.
   */
  reasons: Array<string>;
};

