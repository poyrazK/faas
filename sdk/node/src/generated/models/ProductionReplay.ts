/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The recorded result of replaying a production request in isolation.
 */
export type ProductionReplay = {
  replay_id: string;
  kind: 'replay';
  app: string;
  promotion_attempt_id: string;
  /**
   * Original retained release.
   */
  deployment_id: string;
  /**
   * Isolated copy that answered the GET.
   */
  isolated_deployment_id?: string;
  artifact_pin: string;
  method: 'GET';
  path: string;
  status: 'pending' | 'replayed' | 'unavailable';
  http_status?: number;
  checked_at?: string;
  blocker?: string;
};

