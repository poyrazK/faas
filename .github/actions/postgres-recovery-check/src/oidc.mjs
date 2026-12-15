import { readReleaseRecord } from '../../../../examples/postgres-recovery-webhook/context.mjs';

const exchangeErrors = new Set([
  'invalid_recovery_oidc_assertion',
  'invalid_recovery_oidc_exchange',
  'recovery_handoff_window_closed',
  'recovery_handoff_request_failed',
  'recovery_handoff_credential_capacity',
  'recovery_oidc_audience_mismatch',
  'recovery_oidc_authorization_ended',
  'recovery_oidc_binding_expired',
  'recovery_oidc_binding_revoked',
  'recovery_oidc_repository_mismatch',
  'recovery_oidc_workflow_mismatch',
  'recovery_oidc_commit_mismatch',
  'recovery_oidc_context_mismatch',
  'recovery_oidc_record_mismatch',
  'recovery_oidc_verifier_unavailable',
]);

function httpsURL(value) {
  try {
    const url = new URL(value);
    if (url.protocol === 'https:' && !url.username && !url.password && !url.hash) return url;
  } catch {
    // Report configuration errors without printing the supplied URL.
  }
  return null;
}

async function responseJSON(url, options, failureCode) {
  try {
    const response = await fetch(url, {
      ...options,
      redirect: 'error',
      signal: AbortSignal.timeout(15_000),
    });
    const body = await response.json();
    return { ok: response.ok, status: response.status, body };
  } catch {
    throw new Error(failureCode);
  }
}

async function exchange(recordPath) {
  const bindingID = process.env.INPUT_OIDC_BINDING_ID;
  if (!/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(bindingID) ||
      bindingID === '00000000-0000-0000-0000-000000000000') {
    throw new Error('invalid_recovery_oidc_binding_id');
  }
  const mcpURL = httpsURL(process.env.GREG_MCP_URL);
  if (!mcpURL || mcpURL.pathname !== '/mcp' || mcpURL.search) {
    throw new Error('invalid_recovery_oidc_mcp_url');
  }

  let record;
  try {
    record = await readReleaseRecord(recordPath);
  } catch {
    throw new Error('invalid_release_record');
  }
  if (process.env.GITHUB_SHA !== record.reviewed_commit_sha) {
    throw new Error('reviewed_commit_mismatch');
  }
  if (record.project_id !== process.env.GREG_PROJECT_ID) {
    throw new Error('project_mismatch');
  }
  const requestURL = httpsURL(process.env.ACTIONS_ID_TOKEN_REQUEST_URL);
  const requestToken = process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN;
  if (!requestURL || !requestToken) {
    throw new Error('recovery_oidc_permission_required');
  }
  requestURL.searchParams.set('audience', `gregale:postgres-recovery:${bindingID}`);
  const identity = await responseJSON(requestURL, {
    headers: { Authorization: `Bearer ${requestToken}`, Accept: 'application/json' },
  }, 'recovery_oidc_identity_request_failed');
  if (!identity.ok || typeof identity.body?.value !== 'string' ||
      !/^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/.test(identity.body.value)) {
    throw new Error('recovery_oidc_identity_request_failed');
  }

  const url = new URL('/mcp/recovery-handoff-oidc-exchange', mcpURL);
  const result = await responseJSON(url, {
    method: 'POST',
    headers: { Authorization: `Bearer ${identity.body.value}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ binding_id: bindingID, release_record: { schema_version: 1, ...record } }),
  }, 'recovery_oidc_exchange_failed');
  if (!result.ok && exchangeErrors.has(result.body?.error)) {
    throw new Error(result.body.error);
  }
  const token = result.body?.access_token;
  if (result.status !== 201 || result.body?.token_type !== 'Bearer' ||
      typeof token !== 'string' || !/^gmcp_at_[A-Za-z0-9_-]+$/.test(token) ||
      !(Date.parse(result.body?.expires_at) > Date.now())) {
    throw new Error('recovery_oidc_exchange_failed');
  }
  return token;
}

try {
  // The shell captures stdout and passes the credential to the receipt check.
  process.stdout.write(await exchange(process.argv[2]));
} catch (error) {
  const code = error instanceof Error && /^[a-z0-9_]{1,100}$/.test(error.message)
    ? error.message : 'recovery_oidc_exchange_failed';
  process.stdout.write(code);
  process.exitCode = 2;
}
