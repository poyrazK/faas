/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewInspectionReplay } from './PreviewInspectionReplay.js';
import type { PreviewInspectionResult } from './PreviewInspectionResult.js';
/**
 * The exact preview deployment and any recorded inspection response.
 */
export type PreviewURLInspectionResult = (PreviewInspectionResult & {
  recheck: PreviewInspectionReplay;
});

