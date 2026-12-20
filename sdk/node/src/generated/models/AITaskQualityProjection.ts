/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskQualityArm } from './AITaskQualityArm.js';
/**
 * Projected quality and savings of the candidate against control.
 */
export type AITaskQualityProjection = {
  control: AITaskQualityArm;
  candidate: AITaskQualityArm;
  /**
   * Candidate minus control in percentage points.
   */
  pass_gap_pp: number | null;
  passes_to_beat_control: number | null;
  additional_passes: number | null;
  break_even_status: 'unknown' | 'free_control' | 'above_completions' | 'more_passes' | 'already_cheaper';
};

