/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectStorageReleaseRequirements } from './ObjectStorageReleaseRequirements.js';
import type { QueueReleaseRequirements } from './QueueReleaseRequirements.js';
import type { RestoredObjectProbe } from './RestoredObjectProbe.js';
/**
 * Compare-and-set binding release enforcement for one deployment scope, including evidence age, application acknowledgements and an explicit change reason.
 */
export type SetBindingReleasePolicyRequest = {
  /**
   * Private checked probe inputs by managed binding prefix for GitOps environment qualification. Each supplied probe must match its unexpired restored-object storage requirement.
   */
  environment_object_storage_probes?: Record<string, RestoredObjectProbe>;
  queue_requirements?: QueueReleaseRequirements;
  object_storage_requirements?: ObjectStorageReleaseRequirements;
  mode: 'off' | 'enforce';
  expected_revision: number;
  /**
   * Whole-second Go duration between 1s and 24h.
   */
  max_verification_age?: string;
  require_application_ack?: boolean;
  /**
   * Required for off mode; single line, at most 256 UTF-8 bytes.
   */
  reason?: string;
};

