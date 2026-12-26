/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIComparisonAnswer } from './AIComparisonAnswer.js';
/**
 * Baseline and candidate answers to one case with the judge's verdict.
 */
export type AIComparisonPair = {
  id: string;
  baseline: AIComparisonAnswer;
  candidate: AIComparisonAnswer;
  verdict: string;
};

