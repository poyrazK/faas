/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIComparisonPair } from './AIComparisonPair.js';
import type { AIComparisonTarget } from './AIComparisonTarget.js';
/**
 * A paired model comparison: plan, quote, progress and verdict.
 */
export type AIComparison = {
  id?: string;
  target: number;
  state: 'ready' | 'pending' | 'running' | 'done' | 'failed';
  baseline: AIComparisonTarget;
  candidate: AIComparisonTarget;
  judge: AIComparisonTarget;
  previews?: Record<string, string>;
  eligible?: Array<string>;
  excluded?: Record<string, number>;
  quote?: string;
  verdict?: 'pass' | 'fail' | 'inconclusive';
  reason?: string;
  scored: number;
  losses: number;
  spent_millicents: number;
  pairs?: Array<AIComparisonPair>;
};

