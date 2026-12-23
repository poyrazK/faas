/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretSyncTarget } from './SecretSyncTarget.js';
/**
 * Creates a sync from a provider source into an app scope, a project environment or a secret group.
 */
export type CreateSecretSyncRequest = {
  /**
   * doppler:<project>/<config> or op://<vault>/<item>
   */
  source: string;
  target: SecretSyncTarget;
  /**
   * A Doppler service token for that config, or a 1Password service account token that reads only that vault. Sealed at once and never returned.
   */
  token: string;
  /**
   * Sync only these keys (after the prefix).
   */
  only?: Array<string>;
  /**
   * Prefix added to every key.
   */
  prefix?: string;
  /**
   * Take over existing keys of the same name instead of skipping them.
   */
  adopt?: boolean;
  /**
   * Request a scoped fresh restart when a run changes a value (a group restarts its linked apps). Refused for a project environment.
   */
  restart_on_change?: boolean;
  /**
   * Return the plan and save nothing.
   */
  dry_run?: boolean;
};

