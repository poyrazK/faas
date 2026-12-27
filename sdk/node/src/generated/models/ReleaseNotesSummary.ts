/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A short text an AI model wrote from the commit subjects.
 */
export type ReleaseNotesSummary = {
  id: string;
  state: 'writing' | 'ready' | 'failed';
  text?: string;
  model: string;
  error_code?: string;
  created_at: string;
  finished_at?: string;
};

