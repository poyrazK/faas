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
   * Hours of the day inside a maintenance window, left out of availability.
   */
  maintenance_hours?: number;
};

