/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreflightFinding } from './PreflightFinding.js';
import type { PreflightLevel } from './PreflightLevel.js';
import type { PreflightProfile } from './PreflightProfile.js';
import type { PreflightService } from './PreflightService.js';
/**
 * The assessed result for one source tree: a headline level, the findings
 * behind it, and the run contract that was inferred. A repository that
 * declares several services (Compose, a Procfile, workspace apps) or
 * keeps its one service below the root is answered per service:
 * `services` carries each one's verdict, `level` is the worst of them,
 * `findings` holds only repository-wide observations, and `profile`
 * still describes the repository root.
 *
 */
export type PreflightVerdict = {
  level: PreflightLevel;
  findings?: Array<PreflightFinding>;
  profile: PreflightProfile;
  services?: Array<PreflightService>;
};

