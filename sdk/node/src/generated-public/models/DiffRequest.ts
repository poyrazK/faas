/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppManifest } from './AppManifest.js';
import type { BuildPlan } from './BuildPlan.js';
import type { CanaryPresetSpec } from './CanaryPresetSpec.js';
import type { CreateCronRequest } from './CreateCronRequest.js';
import type { CreateEdgeRuleRequest } from './CreateEdgeRuleRequest.js';
import type { DiffAppConfigPatch } from './DiffAppConfigPatch.js';
import type { DiffEnvRow } from './DiffEnvRow.js';
import type { EventSubscriptionSpec } from './EventSubscriptionSpec.js';
import type { WorkflowSpec } from './WorkflowSpec.js';
/**
 * JSON body for POST /v1/apps/{slug}/diff. Slim
 * purpose-built DTO — every field maps 1:1 to a
 * [deploydiff.Pending] entry via the API handler's adapter.
 * Empty / absent fields mean "no change proposed" (matches
 * the engine's pointer semantics: every nested field is
 * optional; null = "don't touch").
 *
 */
export type DiffRequest = {
  app_config?: DiffAppConfigPatch;
  /**
   * Would-write image reference. Empty = no image deploy
   * proposed. Compared against the baseline's
   * DeploymentResponse.ImageDigest for the immutable-diff
   * check.
   *
   */
  image?: string;
  manifest?: AppManifest;
  /**
   * Per-scope env write. Full-replacement semantics per
   * scope. Keys are scope names ("default",
   * "staging", ...); values are DiffEnvRow arrays.
   *
   */
  env_by_scope?: Record<string, Array<DiffEnvRow>>;
  /**
   * Proposed production event subscription set. An empty array clears the set at cutover and omission leaves it alone.
   */
  event_subscriptions?: Array<EventSubscriptionSpec>;
  crons?: Array<CreateCronRequest>;
  edge_rules?: Array<CreateEdgeRuleRequest>;
  /**
   * Pending per-deployment env scope (production-leveling Stream E). Compared against Baseline.LatestScope; mismatch emits a scope_mismatch break. Empty = default.
   */
  scope?: string | null;
  /**
   * Resolved source/workload intent for a deploy preview. Supplying this makes fresh app creation explicit even when resource values use server defaults.
   */
  build_plan?: BuildPlan;
  /**
   * Proposed initial deployment traffic weight. Mutually exclusive with canary.
   */
  traffic_percent?: number | null;
  /**
   * Proposed canary rollout policy. Mutually exclusive with traffic_percent.
   */
  canary?: (CanaryPresetSpec | null);
  /**
   * Workflow declarations that the deployment would persist.
   */
  workflows?: Array<WorkflowSpec>;
};

