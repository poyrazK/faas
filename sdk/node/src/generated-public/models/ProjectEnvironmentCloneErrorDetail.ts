/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Explains a named clone failure code; for a plan limit it carries the limit, the value reached and a docs link.
 */
export type ProjectEnvironmentCloneErrorDetail = {
  message: string;
  limit?: number;
  observed?: number;
  docs_url?: string;
};

