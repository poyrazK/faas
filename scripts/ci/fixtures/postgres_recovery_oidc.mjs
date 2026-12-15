import assert from 'node:assert/strict';
import { appendFileSync } from 'node:fs';

globalThis.fetch = async (url, options) => {
  const env = process.env;
  assert.equal(options.redirect, 'error');
  if (url.origin === 'https://github-oidc.example.test') {
    assert.equal(url.pathname, '/runner');
    assert.equal(url.searchParams.get('runner'), 'fixture');
    assert.equal(url.searchParams.get('audience'), `gregale:postgres-recovery:${env.INPUT_OIDC_BINDING_ID}`);
    assert.equal(options.headers.Authorization, 'Bearer fixture-github-request-token');
    appendFileSync(env.ACTION_FIXTURE_OIDC_CALLS, 'identity\n');
    return Response.json({ value: 'fixture.github.assertion' });
  }
  assert.equal(url.href, 'https://management.example.test/mcp/recovery-handoff-oidc-exchange');
  assert.equal(options.method, 'POST');
  assert.equal(options.headers.Authorization, 'Bearer fixture.github.assertion');
  const record = JSON.parse(env.INPUT_RELEASE_RECORD);
  assert.deepEqual(JSON.parse(options.body), { binding_id: env.INPUT_OIDC_BINDING_ID, release_record: record });
  appendFileSync(env.ACTION_FIXTURE_OIDC_CALLS, 'exchange\n');
  if (env.ACTION_FIXTURE_OIDC_DENIED) {
    const revoked = env.ACTION_FIXTURE_OIDC_DENIED === 'revoked';
    return Response.json({
      error: revoked ? 'recovery_oidc_binding_revoked' : 'recovery_oidc_workflow_mismatch',
      error_description: 'must not print fixture.github.assertion',
    }, { status: revoked ? 409 : 403 });
  }
  return Response.json({
    access_token: 'gmcp_at_fixture_oidc_bearer',
    token_type: 'Bearer',
    expires_at: new Date(Date.now() + 180_000).toISOString(),
  }, { status: 201 });
};
