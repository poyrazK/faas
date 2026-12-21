/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Token metadata plus one-time plaintext bearer. Save the token securely; it is never retrievable again.
 */
export type CreatePlatformTenantAccessTokenResponse = {
  id: string;
  tenant_id: string;
  name: string;
  prefix: string;
  scopes: Array<'platform_tenant:usage:read' | 'platform_tenant:statements:read' | 'platform_tenant:activation:read' | 'platform_tenant:hostnames:manage' | 'platform_tenant:credentials:read' | 'platform_tenant:credentials:manage' | 'platform_tenant:consumers:manage' | 'platform_tenant:invocations:read' | 'platform_tenant:invocations:manage' | 'platform_tenant:events:read' | 'platform_tenant:events:manage' | 'platform_tenant:stored_workflows:read' | 'platform_tenant:stored_workflows:manage' | 'platform_tenant:plan:read' | 'platform_tenant:plan:manage' | 'platform_tenant:health:read'>;
  created_at: string;
  expires_at: string;
  last_used_at?: string;
  revoked_at?: string;
  /**
   * One-time plaintext bearer; emitted only by create.
   */
  token: string;
};

