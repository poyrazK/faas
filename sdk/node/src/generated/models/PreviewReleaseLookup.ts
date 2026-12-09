/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewReleaseChoice } from './PreviewReleaseChoice.js';
import type { ReleasePreview } from './ReleasePreview.js';
/**
 * The status of commit-based preview lookup, with the exact release or selectable matches.
 */
export type PreviewReleaseLookup = {
  status: 'waiting_for_preview' | 'choose_preview' | 'preview_release' | 'not_found';
  /**
   * Canonical GitHub owner and repository name.
   */
  repo: string;
  commit_sha: string;
  preview?: ReleasePreview;
  preview_choices?: Array<PreviewReleaseChoice>;
  more?: boolean;
  source_url?: string;
};

