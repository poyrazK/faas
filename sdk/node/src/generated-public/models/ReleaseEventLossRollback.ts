/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Current outcome of the automatic checked rollback requested by an event watch.
 */
export type ReleaseEventLossRollback = {
  status: 'pending' | 'requested' | 'verified' | 'blocked' | 'failed';
  /**
   * Event watch that requested the shared operation.
   */
  trigger?: 'event_loss_watch' | 'event_execution_watch';
  target_deployment_id?: string;
  operation_id?: string;
  /**
   * Stable reason for a blocked or failed action.
   */
  code?: string;
  requested_at?: string;
  resolved_at?: string;
};

