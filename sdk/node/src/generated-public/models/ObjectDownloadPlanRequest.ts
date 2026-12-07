/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ObjectDownloadPlanRequest = {
  key: string;
  /**
   * Public immutable version ID. Omit to select the current object.
   */
  version_id?: string;
  /**
   * Strong ETag expected for the current object. Omit when selecting a version ID.
   */
  if_match?: string;
};

