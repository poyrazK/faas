/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One recipient's delivery state.
 */
export type EmailRecipient = {
  id: string;
  address: string;
  /**
   * Delivery status.
   */
  status: 'queued' | 'claimed' | 'submitting' | 'submitted' | 'accepted' | 'bounced' | 'complained' | 'suppressed' | 'failed' | 'uncertain' | 'deferred' | 'cancelled' | 'expired';
  /**
   * Machine status code, for example dsn_5.1.1 or smtp_450.
   */
  code?: string;
  attempts: number;
  updated_at: string;
};

