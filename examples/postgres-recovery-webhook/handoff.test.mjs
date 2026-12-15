import assert from 'node:assert/strict';
import { execFile, spawn } from 'node:child_process';
import { createHmac } from 'node:crypto';
import { once } from 'node:events';
import { copyFile, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';

const exec = promisify(execFile);
const secret = 'fixture-webhook-secret';
const token = 'fixture-mcp-token';
const recoveryTool = 'gregale_get_project_postgres_backup_schedule_recovery';
const applyTool = 'gregale_apply_environment_promotion';
const type = 'postgres.backup.schedule_recovery.finished';
const [projectID, scheduleID, databaseID, operationID, eventID, deliveryID, productionID, stagingID] =
  Array.from({ length: 8 }, (_, i) => `00000000-0000-0000-0000-00000000000${i + 1}`);
const otherDeliveryID = '00000000-0000-0000-0000-000000000009';
const otherOperationID = '00000000-0000-0000-0000-000000000010';
const promotionPlanID = 'a'.repeat(64);
const path = `/v1/projects/shop/backup-schedule-changes/${scheduleID}/recovery-status?database=${databaseID}`;
const args = {
  project: 'shop', plan_id: scheduleID, database: databaseID,
  promotion_plan_id: promotionPlanID, promotion_environment_id: productionID,
};

function signedRequest(attempt, delivery = deliveryID, operation = operationID) {
  const body = JSON.stringify({
    id: delivery, rule: 'app.webhook', rule_name: type,
    payload: { event: type, delivery_id: delivery, attempt, data: {
      event_id: eventID, project_id: projectID, plan_id: scheduleID, database_id: databaseID, operation_id: operation,
      status: 'verified', status_path: path, finished_at: new Date().toISOString(),
    } },
  });
  const timestamp = Math.floor(Date.now() / 1000);
  const signature = createHmac('sha256', secret).update(`${timestamp}.${delivery}.`).update(body).digest('hex');
  return {
    method: 'POST', body,
    headers: {
      'X-Faas-Delivery-Id': delivery, 'X-Faas-Webhook-Timestamp': String(timestamp),
      'X-Faas-Webhook-Signature': `sha256=${signature}`,
    },
  };
}

function listenForReceiver(child) {
  return new Promise((resolve, reject) => {
    let stderr = '';
    child.stderr.on('data', (chunk) => {
      stderr += chunk;
      const port = stderr.match(/Listening on port (\d+)/)?.[1];
      if (port) resolve(`http://127.0.0.1:${port}/gregale`);
    });
    child.once('error', reject);
    child.once('exit', () => reject(new Error(stderr)));
  });
}

test('resolves the signed delivery and hands off production when another environment is blocked', { timeout: 30_000 }, async (t) => {
  const dbDir = await mkdtemp(join(tmpdir(), 'gregale-handoff-'));
  t.after(() => rm(dbDir, { recursive: true, force: true }));
  const promotionReceipt = {
    project: 'shop', project_id: projectID, plan_id: scheduleID, database_id: databaseID,
    recovery: {
      status: 'in_progress', operation_id: operationID,
      webhook_delivery: { status: 'waiting', attempt: 0 },
    },
    environments: [{ environment_id: productionID }, { environment_id: stagingID }],
    promotion_recheck: { status: 'blocked', environments: [
      { environment: 'production', environment_id: productionID, status: 'ready', reason_code: 'environment_backup_check_passed' },
      { environment: 'staging', environment_id: stagingID, status: 'blocked', reason_code: 'environment_backup_check_blocked' },
    ] },
  };
  const freshUntil = new Date(Date.now() + 300_000).toISOString();
  let decision = {
    plan_id: promotionPlanID, environment_id: productionID, action: 'retry', code: 'backups_ready',
    tool: applyTool, arguments: { plan_id: promotionPlanID }, retry_until: freshUntil, fresh_until: freshUntil,
  };
  let calls = 0;
  let onRecoveryCall;
  const server = createServer(async (req, res) => {
    if (req.method === 'GET') {
      assert.ok([path + '&check_promotion=true', path + '&check_promotion=false'].includes(req.url));
      assert.equal(req.headers.authorization, 'Bearer fixture-api-token');
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(promotionReceipt));
      return;
    }
    assert.equal(req.url, '/mcp');
    assert.equal(req.headers.authorization, `Bearer ${token}`);
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const packet = JSON.parse(Buffer.concat(chunks));
    let result;
    if (packet.method === 'tools/list') {
      result = { tools: [{ name: recoveryTool, inputSchema: { type: 'object' } }] };
    } else {
      assert.equal(packet.method, 'tools/call');
      assert.equal(packet.params.name, recoveryTool);
      calls++;
      await onRecoveryCall?.(res);
      if (res.destroyed) return;
      const destination = packet.params.arguments.promotion_environment_id;
      assert.deepEqual(packet.params.arguments, { ...args, promotion_environment_id: destination });
      const isError = destination !== productionID;
      const structuredContent = isError
        ? { code: 'promotion_destination_mismatch' }
        : { ...promotionReceipt, promotion_handoff: decision };
      result = { isError, structuredContent, content: [{ type: 'text', text: 'fixture response' }] };
    }
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: packet.id, result }));
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  const baseURL = `http://127.0.0.1:${server.address().port}`;
  const env = {
    ...process.env, PORT: '0', GREG_WEBHOOK_SECRET: secret,
    GREG_PROJECT: 'shop', GREG_PROJECT_ID: projectID, GREG_ORGANIZATION: '',
    GREG_RECEIVER_DB: join(dbDir, 'receiver.sqlite'),
    GREG_API_BASE_URL: baseURL, GREG_API_TOKEN: 'fixture-api-token',
    GREG_MCP_URL: `${baseURL}/mcp`, GREG_MCP_ACCESS_TOKEN: token,
  };
  const receiver = spawn(process.execPath, ['receiver.mjs', 'serve'], { env, stdio: ['ignore', 'ignore', 'pipe'] });
  t.after(async () => {
    if (receiver.exitCode === null && receiver.signalCode === null) {
      const exited = once(receiver, 'exit');
      receiver.kill();
      await exited;
    }
  });
  const endpoint = await listenForReceiver(receiver);
  const run = async (...cliArgs) => {
    const { stdout } = await exec(process.execPath, ['receiver.mjs', ...cliArgs], { env });
    return JSON.parse(stdout);
  };
  const handoff = (destination = productionID) =>
    run('handoff', deliveryID, '--promotion-plan-id', promotionPlanID, '--environment-id', destination);
  const assertErrorCode = (code) => (error) => error.code === 1 && JSON.parse(error.stderr).code === code;
  const reviewedCommit = 'b'.repeat(40);
  let checkAttempt = 0;
  const ciCheck = async (workflowCommit = reviewedCommit, checkArgs = [
    deliveryID, '--promotion-plan-id', promotionPlanID, '--environment-id', productionID, '--commit-sha', reviewedCommit,
  ], runner = { cwd: process.cwd(), env }) => {
    const summaryPath = join(dbDir, `summary-${++checkAttempt}.md`);
    const command = exec(process.execPath, [
      'ci-check.mjs', ...checkArgs,
    ], { cwd: runner.cwd, env: { ...runner.env, GITHUB_SHA: workflowCommit, GITHUB_STEP_SUMMARY: summaryPath } });
    const { stdout, code = 0 } = await command.catch((error) => {
      if (!Number.isInteger(error.code)) throw error;
      return error;
    });
    return { code, report: JSON.parse(stdout), summary: await readFile(summaryPath, 'utf8') };
  };

  const releaseRecord = join(dbDir, 'release-record.json');
  await writeFile(releaseRecord, JSON.stringify({
    schema_version: 1, project_id: projectID, schedule_plan_id: scheduleID, database_id: databaseID,
    operation_id: operationID, promotion_plan_id: promotionPlanID, environment_id: productionID,
    reviewed_commit_sha: reviewedCommit,
  }));
  const recordArgs = ['--release-record', releaseRecord];
  const context = async () => {
    const result = await exec(process.execPath, ['receiver.mjs', 'context', releaseRecord], {
      env: { ...env, GITHUB_SHA: reviewedCommit },
    }).catch((error) => {
      if (!Number.isInteger(error.code)) throw error;
      return error;
    });
    return { code: result.code ?? 0, report: JSON.parse(result.stdout) };
  };

  const running = await context();
  assert.equal(running.code, 1);
  assert.equal(running.report.outcome, 'waiting');
  assert.equal(running.report.code, 'recovery_in_progress');
  promotionReceipt.recovery.status = 'verified';
  promotionReceipt.recovery.webhook_delivery = { status: 'in_flight', delivery_id: deliveryID, attempt: 1 };

  const unrelated = await fetch(endpoint, signedRequest(1, otherDeliveryID, otherOperationID));
  assert.equal(unrelated.status, 202);
  await unrelated.json();
  const pendingCheck = await ciCheck(reviewedCommit, recordArgs);
  assert.equal(pendingCheck.code, 1);
  assert.equal(pendingCheck.report.code, 'awaiting_verified_delivery');
  assert.equal(pendingCheck.report.delivery_id, undefined);
  assert.match(pendingCheck.summary, /Webhook status `in_flight`/);
  promotionReceipt.recovery.webhook_delivery.delivery_id = otherDeliveryID;
  assert.equal((await context()).report.code, 'delivery_event_mismatch');
  promotionReceipt.recovery.webhook_delivery.delivery_id = deliveryID;
  promotionReceipt.recovery.webhook_delivery.status = 'failed';
  assert.equal((await context()).report.code, 'webhook_retry_pending');
  promotionReceipt.recovery.webhook_delivery.status = 'dead';
  const dead = await context();
  assert.equal(dead.code, 1);
  assert.equal(dead.report.outcome, 'blocked');
  assert.equal(dead.report.code, 'webhook_dead');
  promotionReceipt.recovery.webhook_delivery.status = 'succeeded';
  assert.equal((await context()).report.code, 'verified_delivery_missing');

  promotionReceipt.recovery.webhook_delivery.status = 'in_flight';
  const accepted = await fetch(endpoint, signedRequest(1));
  assert.equal(accepted.status, 202);
  await accepted.json();
  const duplicate = await fetch(endpoint, signedRequest(2));
  assert.equal(duplicate.status, 200);
  assert.equal((await duplicate.json()).duplicate, true);
  assert.equal(calls, 0);
  const readyContext = await context();
  assert.equal(readyContext.code, 0);
  assert.equal(readyContext.report.outcome, 'ready');
  assert.equal(readyContext.report.delivery_id, deliveryID);
  assert.equal((await run('work', deliveryID)).outcome, 'gate_blocked');

  const retry = await handoff();
  assert.equal(retry.delivery_id, deliveryID);
  assert.equal(retry.operation_id, operationID);
  assert.equal(retry.destination.environment, 'production');
  assert.deepEqual(retry.promotion_handoff, decision);
  const readyCheck = await ciCheck();
  assert.equal(readyCheck.code, 0);
  assert.equal(readyCheck.report.schema_version, 1);
  assert.equal(readyCheck.report.commit_sha, reviewedCommit);
  assert.equal(readyCheck.report.destination.environment_id, productionID);
  assert.equal(readyCheck.report.outcome, 'retry');
  assert.deepEqual(readyCheck.report.promotion_handoff, decision);
  assert.match(readyCheck.summary, /Destination `production`/);
  assert.ok(readyCheck.summary.includes(freshUntil));
  assert.doesNotMatch(readyCheck.summary, /staging/);
  const recordCheck = await ciCheck(reviewedCommit, recordArgs);
  assert.equal(recordCheck.code, 0);
  assert.deepEqual(recordCheck.report.promotion_handoff, decision);
  assert.equal(recordCheck.report.operation_id, operationID);
  await assert.rejects(handoff(stagingID), assertErrorCode('promotion_destination_mismatch'));

  const production = promotionReceipt.promotion_recheck.environments[0];
  const blocker = { database_id: databaseID, status: 'unverified', code: 'backup_verification_missing' };
  Object.assign(production, {
    status: 'blocked', reason_code: 'environment_backup_check_blocked',
    backup_check: { databases: [{ backup_check: { ...blocker, passed: false } }] },
  });
  decision = {
    plan_id: promotionPlanID, environment_id: productionID, action: 'wait', code: 'environment_backup_check_blocked',
    tool: recoveryTool, arguments: args,
  };
  const wait = await handoff();
  assert.deepEqual(wait.destination.blockers, [blocker]);
  assert.deepEqual(wait.promotion_handoff, decision);
  const blockedCheck = await ciCheck();
  assert.equal(blockedCheck.code, 1);
  assert.equal(blockedCheck.report.outcome, 'wait');
  assert.deepEqual(blockedCheck.report.destination.blockers, [blocker]);
  assert.match(blockedCheck.summary, /backup_verification_missing/);

  production.status = 'ready';
  production.reason_code = 'environment_backup_check_passed';
  delete production.backup_check;
  decision = { plan_id: promotionPlanID, environment_id: productionID, action: 'renew_approval', code: 'approval_expired' };
  assert.deepEqual((await handoff()).promotion_handoff, decision);
  const expiredCheck = await ciCheck();
  assert.equal(expiredCheck.code, 1);
  assert.equal(expiredCheck.report.outcome, 'renew_approval');
  assert.equal(expiredCheck.report.code, 'approval_expired');
  assert.match(expiredCheck.summary, /Renew the promotion approval/);
  assert.doesNotMatch(expiredCheck.summary, /Retry before/);

  const callsBeforeMismatch = calls;
  const wrongCommit = await ciCheck('c'.repeat(40));
  assert.equal(wrongCommit.code, 2);
  assert.equal(wrongCommit.report.code, 'reviewed_commit_mismatch');
  assert.equal(calls, callsBeforeMismatch);
  delete decision.environment_id;
  await assert.rejects(handoff(), assertErrorCode('invalid_handoff_response'));
  assert.equal(calls, 9);

  // Stage only the files used on the hosted runner, with only its MCP configuration.
  const hostedDir = join(dbDir, 'hosted');
  await mkdir(hostedDir);
  for (const file of ['ci-check.mjs', 'context.mjs', 'handoff.mjs']) {
    await copyFile(file, join(hostedDir, file));
  }
  const hostedEnv = {
    ...process.env, GREG_PROJECT: env.GREG_PROJECT, GREG_PROJECT_ID: env.GREG_PROJECT_ID,
    GREG_MCP_URL: env.GREG_MCP_URL, GREG_MCP_ACCESS_TOKEN: env.GREG_MCP_ACCESS_TOKEN,
  };
  for (const name of ['GREG_RECEIVER_DB', 'GREG_WEBHOOK_SECRET', 'GREG_API_BASE_URL', 'GREG_API_TOKEN']) {
    delete hostedEnv[name];
  }
  const hostedRunner = { cwd: hostedDir, env: hostedEnv };
  const receiptCheck = (commit = reviewedCommit, extra = []) =>
    ciCheck(commit, ['--evidence-source', 'receipt', ...recordArgs, ...extra], hostedRunner);
  const waitReceipt = (seconds) => receiptCheck(reviewedCommit, ['--wait-seconds', String(seconds)]);
  delete promotionReceipt.recovery.webhook_delivery;
  decision = {
    plan_id: promotionPlanID, environment_id: productionID, action: 'retry', code: 'backups_ready',
    tool: applyTool, arguments: { plan_id: promotionPlanID }, retry_until: freshUntil, fresh_until: freshUntil,
  };
  const hostedReady = await receiptCheck();
  assert.equal(hostedReady.code, 0, hostedReady.report.code);
  assert.equal(hostedReady.report.evidence_source, 'receipt');
  assert.equal(hostedReady.report.operation_id, operationID);
  assert.equal(hostedReady.report.recovery_status, 'verified');
  assert.equal(hostedReady.report.delivery_id, undefined);
  assert.deepEqual(hostedReady.report.promotion_handoff, decision);
  assert.match(hostedReady.summary, /Evidence `receipt`/);

  promotionReceipt.recovery.operation_id = otherOperationID;
  const wrongOperation = await receiptCheck();
  assert.equal(wrongOperation.code, 2);
  assert.equal(wrongOperation.report.code, 'receipt_mismatch');
  promotionReceipt.recovery.operation_id = operationID;

  promotionReceipt.recovery.status = 'in_progress';
  const prematureRetry = await receiptCheck();
  assert.equal(prematureRetry.code, 2);
  assert.equal(prematureRetry.report.code, 'invalid_handoff_response');
  decision = {
    plan_id: promotionPlanID, environment_id: productionID, action: 'wait', code: 'backup_schedule_recovery_in_progress',
    tool: recoveryTool, arguments: args, poll_after_seconds: 10, poll_until: freshUntil,
  };
  const hostedWait = await receiptCheck();
  assert.equal(hostedWait.code, 1);
  assert.deepEqual(hostedWait.report.promotion_handoff, decision);
  assert.match(hostedWait.summary, /Poll every 10 seconds/);

  promotionReceipt.recovery.status = 'verified';
  decision = { plan_id: promotionPlanID, environment_id: productionID, action: 'renew_approval', code: 'approval_expired' };
  const hostedExpired = await receiptCheck();
  assert.equal(hostedExpired.code, 1);
  assert.equal(hostedExpired.report.outcome, 'renew_approval');
  assert.match(hostedExpired.summary, /Renew the promotion approval/);
  assert.equal((await receiptCheck('c'.repeat(40))).report.code, 'reviewed_commit_mismatch');
  assert.equal(calls, 14);

  function activeWait() {
    promotionReceipt.recovery.status = 'in_progress';
    decision = {
      plan_id: promotionPlanID, environment_id: productionID, action: 'wait', code: 'backup_schedule_recovery_in_progress',
      tool: recoveryTool, arguments: args, poll_after_seconds: 1, poll_until: freshUntil,
    };
  }

  activeWait();
  const timestamps = [];
  onRecoveryCall = () => {
    timestamps.push(performance.now());
    if (timestamps.length === 2) {
      promotionReceipt.recovery.status = 'verified';
      decision = {
        plan_id: promotionPlanID, environment_id: productionID, action: 'retry', code: 'backups_ready',
        tool: applyTool, arguments: { plan_id: promotionPlanID }, retry_until: freshUntil, fresh_until: freshUntil,
      };
    }
  };
  const retryAfterWait = await waitReceipt(5);
  assert.equal(retryAfterWait.code, 0, retryAfterWait.report.code);
  assert.deepEqual(retryAfterWait.report.promotion_handoff, decision);
  assert.equal(retryAfterWait.report.polling.reads, 2);
  assert.equal(retryAfterWait.report.polling.stop_reason, 'decision_returned');
  assert.equal(timestamps.length, 2);
  assert.ok(timestamps[1] - timestamps[0] >= 1_000);
  onRecoveryCall = undefined;

  activeWait();
  decision.poll_until = new Date(Date.now() + 400).toISOString();
  const closedWindow = await waitReceipt(5);
  assert.equal(closedWindow.code, 1);
  assert.equal(closedWindow.report.outcome, 'wait');
  assert.equal(closedWindow.report.polling.reads, 1);
  assert.equal(closedWindow.report.polling.stop_reason, 'poll_window_closed');

  activeWait();
  decision.poll_after_seconds = 10;
  const shortBudget = await waitReceipt(2);
  assert.equal(shortBudget.code, 1);
  assert.equal(shortBudget.report.polling.reads, 1);
  assert.equal(shortBudget.report.polling.stop_reason, 'wait_budget_exhausted');

  activeWait();
  const beforeSlowRead = calls;
  onRecoveryCall = async (response) => {
    if (calls === beforeSlowRead + 2) await once(response, 'close');
  };
  const slowRead = await waitReceipt(3);
  assert.equal(slowRead.code, 1);
  assert.deepEqual(slowRead.report.promotion_handoff, decision);
  assert.equal(slowRead.report.polling.reads, 2);
  assert.equal(slowRead.report.polling.stop_reason, 'wait_budget_exhausted');
  assert.equal(calls, beforeSlowRead + 2);

  activeWait();
  const beforeRenewal = calls;
  onRecoveryCall = () => {
    if (calls === beforeRenewal + 2) {
      promotionReceipt.recovery.status = 'verified';
      decision = { plan_id: promotionPlanID, environment_id: productionID, action: 'renew_approval', code: 'approval_expired' };
    }
  };
  const expiredDuringWait = await waitReceipt(5);
  assert.equal(expiredDuringWait.code, 1);
  assert.deepEqual(expiredDuringWait.report.promotion_handoff, decision);
  assert.equal(expiredDuringWait.report.polling.reads, 2);
  assert.equal(expiredDuringWait.report.polling.stop_reason, 'decision_returned');
  assert.equal(calls, beforeRenewal + 2);
});
