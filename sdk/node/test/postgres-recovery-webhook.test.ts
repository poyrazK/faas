import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import test from 'node:test';
import {
  checkPostgresRecoveryWebhook,
  createClient,
  POSTGRES_RECOVERY_FINISHED_EVENT,
  PostgresRecoveryWebhookError,
  verifyPostgresRecoveryWebhook,
  WebhookVerificationError,
} from '../src/preview.js';

const secret = 'fixture-secret';
const timestamp = 1_800_000_000;
const deliveryId = '00000000-0000-0000-0000-000000000001';
const projectId = '00000000-0000-0000-0000-000000000002';
const planId = '00000000-0000-0000-0000-000000000003';
const databaseId = '00000000-0000-0000-0000-000000000004';
const operationId = '00000000-0000-0000-0000-000000000005';
const eventId = '00000000-0000-0000-0000-000000000006';
const project = 'shop';
const scope = { project, projectId };
const orgScope = { ...scope, organization: 'store-team' };
const route = `/projects/${project}/backup-schedule-changes/${planId}/recovery-status?database=${databaseId}`;
const payload = {
  event_id: eventId,
  project_id: projectId,
  plan_id: planId,
  database_id: databaseId,
  operation_id: operationId,
  status: 'verified',
  finished_at: '2026-12-04T08:21:52.123456789Z',
  status_path: `/v1${route}`,
};

function jsonEvent(data: object = payload, ruleName: string = POSTGRES_RECOVERY_FINISHED_EVENT) {
  return {
    id: deliveryId, rule: 'app.webhook', rule_name: ruleName,
    payload: { event: ruleName, delivery_id: deliveryId, attempt: 1, data },
  };
}

function cloudEvent(data: object = payload) {
  return { specversion: '1.0', id: deliveryId, type: POSTGRES_RECOVERY_FINISHED_EVENT, source: 'urn:gregale:app:ci', data };
}

function signedHeaders(body: Buffer) {
  const signature = createHmac('sha256', secret).update(`${timestamp}.${deliveryId}.`).update(body).digest('hex');
  return {
    'X-Faas-Delivery-Id': deliveryId,
    'X-Faas-Webhook-Timestamp': String(timestamp),
    'X-Faas-Webhook-Signature': `sha256=${signature}`,
  };
}

function verify(envelope: object, expectedScope = scope) {
  const body = Buffer.from(JSON.stringify(envelope, null, 2));
  return verifyPostgresRecoveryWebhook(secret, signedHeaders(body), body, expectedScope, { now: timestamp * 1000 });
}

test('verifies both dispatcher envelopes and preserves the signed delivery identity', () => {
  const expected = {
    deliveryId, timestamp: new Date(timestamp * 1000),
    event: {
      eventId, projectId, planId, databaseId, operationId, status: 'verified',
      finishedAt: payload.finished_at, statusPath: payload.status_path,
    },
  };
  assert.deepEqual(verify(jsonEvent()), expected);
  assert.deepEqual(verify(cloudEvent()), expected);
  const retry = jsonEvent();
  retry.payload.attempt = 2;
  assert.deepEqual(verify(retry), expected);
});

test('checks the signature before decoding the payload', () => {
  const rawBody = Buffer.from(JSON.stringify(jsonEvent()));
  const brokenJSON = Buffer.from('{');
  assert.throws(() => verifyPostgresRecoveryWebhook(secret, signedHeaders(rawBody), brokenJSON, scope, { now: timestamp * 1000 }),
    { name: WebhookVerificationError.name, code: 'bad_signature' });
  assert.throws(() => verifyPostgresRecoveryWebhook(secret, signedHeaders(brokenJSON), brokenJSON, scope, { now: timestamp * 1000 }),
    { name: PostgresRecoveryWebhookError.name, code: 'invalid_event' });
});

test('rejects other events, malformed receipts and misrouted deliveries', () => {
  for (const envelope of [
    jsonEvent(payload, 'workflow.finished'),
    { ...jsonEvent(), id: eventId },
    { ...cloudEvent(), specversion: '0.3' },
    jsonEvent({ ...payload, operation_id: 'not-a-uuid' }),
    jsonEvent({ ...payload, status: 'in_progress' }),
  ]) {
    assert.throws(() => verify(envelope), { code: 'invalid_event' });
  }
  for (const data of [
    { ...payload, project_id: databaseId },
    { ...payload, status_path: `https://example.net${payload.status_path}` },
    { ...payload, status_path: payload.status_path.replace(databaseId, operationId) },
  ]) {
    assert.throws(() => verify(jsonEvent(data)), { code: 'scope_mismatch' });
  }
  assert.throws(() => verify(jsonEvent(), orgScope), { code: 'scope_mismatch' });
});

function fixtureReceipt(status = 'verified', promotionStatus: string | undefined = 'ready') {
  return {
    project, project_id: projectId, plan_id: planId, database_id: databaseId,
    recovery: { status, operation_id: operationId, error_code: status === 'failed' ? 'verification_failed' : undefined },
    promotion_recheck: promotionStatus === undefined ? undefined : { status: promotionStatus, environments: [] },
  };
}

function mockClient(receipt: unknown, expectedRoute = `/v1${route}`, checkPromotion = true) {
  return createClient('https://api.example.test', {
    token: 'fixture-api-key',
    fetch: async (input, init) => {
      assert.equal(String(input), `https://api.example.test${expectedRoute}&check_promotion=${checkPromotion}`);
      assert.equal(init?.method, 'GET');
      assert.equal(new Headers(init?.headers).get('Authorization'), 'Bearer fixture-api-key');
      return Response.json(receipt);
    },
  });
}

test('reads the exact signed recovery using the bound personal or organization client', async () => {
  const ready = fixtureReceipt();
  const { event } = verify(jsonEvent());
  const decision = await checkPostgresRecoveryWebhook(mockClient(ready), scope, event);
  assert.equal(decision.outcome, 'verified');
  assert.deepEqual(decision.receipt, JSON.parse(JSON.stringify(ready)));
  const orgRoute = `/v1/orgs/store-team${route}`;
  const orgEvent = verify(cloudEvent({ ...payload, status_path: orgRoute }), orgScope).event;
  assert.equal((await checkPostgresRecoveryWebhook(mockClient(ready, orgRoute), orgScope, orgEvent)).outcome, 'verified');
});

test('reports failed recovery and blocked or incomplete promotion evidence', async () => {
  const { event } = verify(jsonEvent());
  for (const status of ['blocked', 'incomplete']) {
    const decision = await checkPostgresRecoveryWebhook(mockClient(fixtureReceipt('verified', status)), scope, event);
    assert.equal(decision.outcome, 'gate_blocked');
    assert.equal(decision.reason, status);
  }
  const missing = await checkPostgresRecoveryWebhook(mockClient({ ...fixtureReceipt(), promotion_recheck: undefined }), scope, event);
  assert.equal(missing.outcome, 'gate_blocked');
  assert.equal(missing.reason, 'missing_promotion_recheck');
  const failed = verify(jsonEvent({ ...payload, status: 'failed', error_code: 'verification_failed' })).event;
  assert.equal(failed.errorCode, 'verification_failed');
  const decision = await checkPostgresRecoveryWebhook(mockClient(fixtureReceipt('failed'), payload.status_path, false), scope, failed);
  assert.equal(decision.outcome, 'recovery_failed');
  assert.equal(decision.receipt.recovery.error_code, 'verification_failed');
});

test('fails closed if a receipt belongs to different recovery coordinates', async () => {
  const { event } = verify(jsonEvent());
  const receipt = fixtureReceipt();
  for (const wrongReceipt of [
    null,
    { ...receipt, project: 'other-shop' },
    { ...receipt, project_id: planId },
    { ...receipt, plan_id: operationId },
    { ...receipt, database_id: operationId },
    { ...receipt, recovery: { ...receipt.recovery, operation_id: databaseId } },
    { ...receipt, recovery: { ...receipt.recovery, status: 'failed' } },
  ]) {
    await assert.rejects(checkPostgresRecoveryWebhook(mockClient(wrongReceipt), scope, event), { code: 'receipt_mismatch' });
  }
  const unrelated = createClient('https://api.example.test', { fetch: async () => assert.fail('unexpected fetch') });
  await assert.rejects(checkPostgresRecoveryWebhook(unrelated, orgScope, event), { code: 'scope_mismatch' });
});
