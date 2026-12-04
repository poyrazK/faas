/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An offer to switch one enforced observe or warn WAF rule to block.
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
   * The rule's WAF mode now.
   */
  mode: 'observe' | 'warn';
  /**
   * The rule's paranoia level now; block runs at level 1.
   */
  paranoia_level: number;
  /**
   * What the review showed.
   */
  reason: string;
};

