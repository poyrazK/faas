/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Renders a missing object of a public bucket through the app.
 */
export type ObjectDeriveRule = {
  name: string;
  /**
   * Object key pattern: {name} matches one path segment, {name...} the rest of the key.
   */
  pattern: string;
  /**
   * App path Gregale calls with the placeholders as query parameters.
   */
  route: string;
  /**
   * Key template of the object rendered from; when set the source must exist before the app is woken.
   */
  source?: string;
  /**
   * Allowed values per placeholder.
   */
  values?: Record<string, Array<string>>;
  /**
   * Largest rendered object stored; default 10 MiB.
   */
  max_bytes?: number;
  enabled?: boolean;
  readonly managed_by?: 'api' | 'manifest';
};

