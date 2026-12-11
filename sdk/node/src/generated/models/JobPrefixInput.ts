/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A bucket prefix a run, or a job's runs, list (ADR-20261211103408).
 */
export type JobPrefixInput = {
  /**
   * obj://<app-id>/<bucket-id>/<prefix>; the prefix may be empty.
   */
  uri: string;
  /**
   * Key globs relative to the prefix; * and ? stay within a segment, ** crosses segments. An object is selected when any glob matches.
   */
  include?: Array<string>;
  min_size?: number;
  max_size?: number;
  modified_after?: string;
  /**
   * Output key template ({key} {dir} {name} {stem} {ext}) with a literal prefix; an object whose output exists gets no task.
   */
  skip_if_exists?: string;
  per_task?: number;
  /**
   * The only key prefix the run's credential may write. Without it the credential is read-only.
   */
  output_prefix?: string;
  /**
   * Add presigned GET URLs to each task's object list.
   */
  presign?: boolean;
  /**
   * On a job only: runs list objects modified since the job's last successful prefix run.
   */
  incremental?: boolean;
};

