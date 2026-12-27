/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Without integration_id, a model Gregale supplies writes the summary.
 */
export type CreateReleaseNotesSummaryRequest = {
  against?: string;
  integration_id?: string;
  /**
   * Required with integration_id.
   */
  model?: string;
  regenerate?: boolean;
};

