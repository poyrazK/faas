/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One page's result in a visual check.
 */
export type VisualCheckPage = {
  path: string;
  state: 'first' | 'unchanged' | 'changed' | 'failed';
  /**
   * What the pictures do not show, such as another status.
   */
  note?: string;
  /**
   * Share of the page that differs. Absent when the pictures were not compared.
   */
  changed_percent?: number;
  status_before?: number;
  status_after?: number;
  /**
   * The pictures that can be downloaded.
   */
  pictures: Array<'before' | 'after' | 'difference'>;
};

