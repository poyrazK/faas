/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * POST /v1/orgs/{slug}/keys body. Mirrors `CreateKeyRequest` (keeps them in lockstep) — label + optional scopes. Empty `scopes` defaults to `["admin"]` so existing callers preserve the legacy full-access behavior. rev2.
 */
export type CreateOrgAPIKeyRequest = {
  label?: string;
  /**
   * Requested permission set for the org-scoped key. Unknown scopes are rejected; github:manage controls customer GitHub connection stored workflow; object-storage data scopes also require an explicit logical-bucket grant. The legacy and org-scoped key vocabularies remain identical.
   */
  scopes?: Array<'admin' | 'apps:read' | 'deploy:write' | 'secrets:read' | 'secrets:write' | 'usage:read' | 'runs:read' | 'runs:write' | 'sandboxes:read' | 'sandboxes:write' | 'sandboxes:identity' | 'build_cache:read' | 'build_cache:write' | 'market:call' | 'env:read' | 'env:write' | 'registry_credentials:read' | 'registry_credentials:write' | 'upstreams:write' | 'metrics:write' | 'delayed_tasks:read' | 'delayed_tasks:write' | 'events:publish' | 'queues:send' | 'queues:consume' | 'apps:invoke' | 'storage:manage' | 'storage:read' | 'storage:write' | 'postgres:manage' | 'postgres:read' | 'data:read' | 'project_environments:read' | 'project_environments:qualify' | 'github:manage'>;
  /**
   * Slugs of the organization's projects the key is limited to. Only an agent key can be limited; it then reaches only those projects' apps and cannot carry Postgres scopes. Omit for every project.
   */
  projects?: Array<string>;
  /**
   * Kinds of action the organization's agent key must have a person approve; the organization's floor applies on top. Omit for every kind, empty for none.
   */
  approval_categories?: Array<'delete' | 'production' | 'credentials' | 'billing'>;
  /**
   * Organization role the key acts with. Omit for the creator's role; an owner's key acts as admin. The key belongs to the organization and keeps working when its creator leaves.
   */
  role?: 'admin' | 'developer' | 'viewer' | 'billing';
};

