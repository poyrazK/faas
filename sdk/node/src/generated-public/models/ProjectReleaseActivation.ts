/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A committed switch of the project release graph.
 */
export type ProjectReleaseActivation = {
  id: string;
  release_id: string;
  previous_release_id?: string;
  rollback_source_release_id?: string;
  recorded_at: string;
};

