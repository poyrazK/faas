/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiff } from './ReleaseDiff.js';
import type { ReleaseNotesCommit } from './ReleaseNotesCommit.js';
import type { ReleaseNotesPullRequest } from './ReleaseNotesPullRequest.js';
import type { ReleaseNotesSummary } from './ReleaseNotesSummary.js';
/**
 * What a release brought since the release before it.
 */
export type ReleaseNotes = {
  app: string;
  commits: Array<ReleaseNotesCommit>;
  /**
   * Commits the earlier release had and this one does not.
   */
  removed_commits?: Array<ReleaseNotesCommit>;
  /**
   * Every new commit, including those not listed.
   */
  total_commits: number;
  pull_requests: Array<ReleaseNotesPullRequest>;
  authors: Array<string>;
  commits_known: boolean;
  /**
   * Why the commits are not listed.
   */
  commits_note?: string;
  changes: ReleaseDiff;
  summary?: ReleaseNotesSummary;
};

