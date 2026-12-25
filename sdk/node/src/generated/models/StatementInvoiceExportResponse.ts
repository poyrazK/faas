/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BillingProvider } from './BillingProvider.js';
/**
 * A finalized statement's invoice in the account's billing provider.
 */
export type StatementInvoiceExportResponse = {
  statement_id: string;
  provider: BillingProvider;
  customer: string;
  /**
   * creating means an earlier attempt stopped part-way; repeat the export to resume it.
   */
  status: 'creating' | 'completed';
  invoice_id?: string;
  dashboard_url?: string;
  currency: string;
  /**
   * Invoice total in the currency's minor unit (cents): the statement total rounded to the cent.
   */
  amount_minor: number;
  livemode: boolean;
  /**
   * What the provider was asked to do with the invoice when the export began.
   */
  collection?: 'none' | 'send' | 'charge';
  /**
   * Whether Stripe Tax calculated this invoice's tax.
   */
  automatic_tax?: boolean;
  created_at: string;
  completed_at?: string;
  source_kind?: 'app_consumer' | 'platform_tenant' | 'product_control';
  /**
   * The provider invoice's status as last read by Gregale; deleted means the provider no longer has it. Absent until the first sync.
   */
  payment_status?: 'draft' | 'open' | 'paid' | 'void' | 'uncollectible' | 'deleted';
  amount_paid_minor?: number;
  amount_remaining_minor?: number;
  /**
   * What Stripe refunded of a paid invoice, as last read by Gregale. The status stays paid. Absent until it was read; Paddle and Lago refunds are not read.
   */
  amount_refunded_minor?: number;
  due_at?: string;
  paid_at?: string;
  /**
   * The provider's customer-facing invoice or checkout page once there is one.
   */
  hosted_invoice_url?: string;
  /**
   * Open, past its due date, with an amount remaining.
   */
  overdue?: boolean;
  status_synced_at?: string;
  /**
   * A reviewed Stripe issuance or delivery can be resumed.
   */
  stripe_send_pending?: boolean;
  /**
   * When Stripe finalized this reviewed draft.
   */
  stripe_issued_at?: string;
  /**
   * When Stripe accepted the manual invoice send.
   */
  stripe_sent_at?: string;
};

