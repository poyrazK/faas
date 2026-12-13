/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A database task request. The script travels over the attach session; the request names its SHA-256 and size.
 */
export type CreatePostgresDatabaseTaskRequest = {
  /**
   * read: one statement in a READ ONLY transaction that is rolled back. write: the script in autocommit mode; needs postgres:manage.
   */
  mode: 'read' | 'write';
  /**
   * The script's SHA-256 in lowercase hex.
   */
  script_sha256: string;
  script_bytes: number;
  /**
   * Rows kept per result; default 500.
   */
  max_rows?: number;
  /**
   * Statement timeout; default 30 in read mode and 600 in write mode.
   */
  timeout_seconds?: number;
};

