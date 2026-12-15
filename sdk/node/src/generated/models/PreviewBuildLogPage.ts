/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBuildLogLine } from './PreviewBuildLogLine.js';
/**
 * A forward page of retained build output for a pinned preview build.
 */
export type PreviewBuildLogPage = {
  build_id: string;
  status: 'available' | 'unavailable';
  lines: Array<PreviewBuildLogLine>;
  after_seq: string;
  next_after_seq: string;
  more: boolean;
};

