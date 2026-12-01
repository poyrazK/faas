/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EdgeRuleRecipeSuggestion } from './EdgeRuleRecipeSuggestion.js';
import type { EdgeWAFPromotion } from './EdgeWAFPromotion.js';
/**
 * Protection recipes suggested from the app's traffic.
 */
export type EdgeRuleRecipeSuggestionsResponse = {
  /**
   * Telemetry window the suggestions read, in days: 7d, or the plan's telemetry retention when shorter.
   */
  window: string;
  /**
   * Start of the telemetry window.
   */
  since: string;
  /**
   * Ranked suggestions, at most five.
   */
  suggestions: Array<EdgeRuleRecipeSuggestion>;
  /**
   * WAF rules whose false-positive review is clean, offered a switch to block (ADR-20261020105000 amendment 2). Absent when there is none or WAF blocking is not available to the account.
   */
  waf_promotions?: Array<EdgeWAFPromotion>;
};

