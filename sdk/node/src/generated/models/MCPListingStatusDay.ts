/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One UTC day of the status strip.
 */
export type MCPListingStatusDay = {
  date: string;
  enough_calls: boolean;
  availability_percent?: number;
  /**
   * this day's hours of scheduled maintenance, not counted against availability
   */
  maintenance_hours?: number;
};

