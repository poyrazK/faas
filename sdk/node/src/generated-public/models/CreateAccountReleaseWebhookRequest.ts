/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Subscribe to account release outcomes, environment GitOps status transitions, and agent approval requests and decisions.
 */
export type CreateAccountReleaseWebhookRequest = {
  target_url: string;
  webhook_secret: string;
  event_filter: Array<'deployment.live' | 'deployment.failed' | 'rollout.completed' | 'rollout.aborted' | 'release.notes.ready' | 'environment.gitops.changed' | 'agent.approval.requested' | 'agent.approval.approved' | 'agent.approval.denied' | 'agent.connection.paused' | 'execution.finished' | 'execution.budget.threshold' | 'execution.pipeline.finished' | 'sandbox.ready' | 'sandbox.paused' | 'sandbox.resumed' | 'sandbox.ended' | 'sandbox.expiring' | 'sandbox.upload_limit_reached' | 'sandbox.connections_refused' | 'sandbox.job.finished' | 'sandbox.action.finished' | 'sandbox.recording.finished' | 'sandbox.run.finished' | 'sandbox.pipeline.finished' | 'sandbox.pipeline.superseded' | 'sandbox.stage.retry_scheduled' | 'sandbox.pipeline.budget_exceeded'>;
  retry_policy?: 'default' | 'aggressive' | 'none';
  delivery_format?: 'json' | 'cloudevents';
  enabled?: boolean;
};

