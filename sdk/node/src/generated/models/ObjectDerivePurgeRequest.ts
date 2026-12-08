/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Which of a rule's rendered objects to delete, one page at a time.
 */
export type ObjectDerivePurgeRequest = {
  source?: string;
  dry_run?: boolean;
  /**
   * Resume past this key, a previous result's next.
   */
  after?: string;
};

