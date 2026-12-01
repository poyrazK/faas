/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An offer to switch one observe or warn WAF rule to block.
 */
export type EdgeWAFPromotion = {
  /**
   * The WAF rule's id.
   */
  rule_id: string;
  /**
   * The WAF rule's name.
   */
  rule_name?: string;
  /**
   * The rule's WAF mode now (block only on a log-mode rule, which is never scored).
   */
  mode: 'observe' | 'warn' | 'block';
  /**
   * The rule's edge-rule mode now; a log-mode rule must also be enforced.
   */
  rule_mode: 'enforce' | 'log';
  /**
   * The rule's paranoia level now; block runs at level 1.
   */
  paranoia_level: number;
  /**
   * What the review showed.
   */
  reason: string;
};

