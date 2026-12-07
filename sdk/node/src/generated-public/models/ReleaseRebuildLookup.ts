/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleasePreview } from './ReleasePreview.js';
import type { ReleaseRebuildChoice } from './ReleaseRebuildChoice.js';
export type ReleaseRebuildLookup = {
  source_url: string;
  /**
   * Additional accessible receipts match.
   */
  more?: boolean;
  preview?: ReleasePreview;
  choices: Array<ReleaseRebuildChoice>;
};

