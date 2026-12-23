/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A path a workspace sync refused: what the push sent (local), what the sandbox holds (remote) and what the push expected there (base), each a version such as f:<sha256>, s:<sha256> for a link, or - for absent.
 */
export type SandboxSyncConflict = {
  /**
   * Path relative to the synced directory.
   */
  path: string;
  local: string;
  remote: string;
  base: string;
};

