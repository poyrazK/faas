/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A pushed fix requires branch and fix_commit together. For Gregale publication, provide validation_run_id and omit both.
 */
export type RepairSubmissionReport = {
  /**
   * Supply a verified hosted run instead of local evidence.
   */
  validation_run_id?: string;
  branch?: string;
  fix_commit?: string;
  tested_source_tree?: string;
  local_http_status?: number;
};

