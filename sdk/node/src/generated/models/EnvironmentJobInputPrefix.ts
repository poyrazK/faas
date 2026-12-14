/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A bucket prefix every scheduled run lists (preview). Each selected object becomes a task input, and tasks read the bucket and write the output prefix through a run-scoped credential. Gregale resolves the bucket when the environment's workloads have deployed; the release doesn't activate until it resolves.
 */
export type EnvironmentJobInputPrefix = {
  /**
   * The bucket's name.
   */
  bucket: string;
  /**
   * The workload whose app owns the bucket. Empty means the scheduled workload itself.
   */
  workload?: string;
  /**
   * The bucket's scope within that app. Defaults to the environment's slug, the scope the environment's deployments create their buckets in.
   */
  scope?: string;
  /**
   * Key prefix to list; empty lists the whole bucket.
   */
  prefix?: string;
  /**
   * Key globs, relative to the prefix, that select objects. `*` and `?` stay within one segment; `**` crosses segments.
   */
  include?: Array<string>;
  /**
   * Smallest object size in bytes, inclusive.
   */
  min_size?: number;
  /**
   * Largest object size in bytes, inclusive.
   */
  max_size?: number;
  /**
   * Objects last modified at or before this time are skipped.
   */
  modified_after?: string;
  /**
   * Output key template ({key} {dir} {name} {stem} {ext}); an object whose output exists gets no task.
   */
  skip_if_exists?: string;
  /**
   * Objects per task.
   */
  per_task?: number;
  /**
   * The only key prefix the run's credential may write.
   */
  output_prefix?: string;
  /**
   * Give each scheduled task's object list presigned GET URLs.
   */
  presign?: boolean;
  /**
   * List only objects modified since the job's last successful prefix run.
   */
  incremental?: boolean;
};

