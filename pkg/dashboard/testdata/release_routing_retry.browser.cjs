'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const { chromium } = require('playwright-core');

const deployment = 'b250d74311c54839bccf1f858660bf5e';
const incident = '8e490c86-db93-4881-90bf-8c3fcb45adef';
const accepted = '2026-12-01T10:00:00.123456Z';
const observed = '2026-12-01T11:00:00Z';
const protectionDeadline = '2026-12-02T11:00:00Z';
const origin = 'https://gregale.test';
const pagePath = '/dashboard/releases/' + deployment;
const releasePath = '/v1/deployments/' + deployment;
const incidentPath = releasePath + '/event-routing-incidents/' + incident;
const html = readFileSync(join(__dirname, '../templates/release.html'), 'utf8')
  .replaceAll('{{.Title}}', 'Release').replaceAll('{{.Nonce}}', 'fixture').replaceAll('{{.Data.DeploymentID}}', deployment);

function retryable(eventID, acceptanceID, jobSuffix) {
  const jobID = 'd7bea374-529f-4baa-8f4b-b5d4a50efa8' + jobSuffix;
  return {
    job_id: jobID, event_source: 'ledger', event_id: eventID, accepted_at: accepted, receipt_available: true,
    status: 'routing_retryable', routing_state: 'failed', item_url: `/v1/event-replays/${jobID}/items?acceptance_id=${acceptanceID}`,
    retry: { job_id: jobID, acceptance_id: acceptanceID, expected_accepted_at: accepted, expected_generation: '9007199254741017' },
  };
}

test('saves routing batches, replays handlers, and cancels remaining work', async (t) => {
  const stale = retryable('stale', '9007199254740999', '1');
  const queued = retryable('ready', '9007199254741000', '2');
  const expired = retryable('expired', '9007199254741001', '2');
  const busy = retryable('busy', '9007199254741002', '3');
  const untouched = retryable('unselected', '9007199254741003', '2');
  const older = retryable('older-page', '9007199254741004', '3');
  const { retry: _, ...readOnly } = retryable('read-only', '9007199254741005', '3');
  const batchID = '2039d249-473a-444c-8378-1a1bc1e279fa';
  const endpoint = incidentPath + '/recovery/retry-batches';
  const selection = [stale, queued, expired, busy];
  const browser = await chromium.launch({ executablePath: process.env.GREGALE_TEST_CHROMIUM || '/usr/bin/chromium' });
  t.after(() => browser.close());
  const context = await browser.newContext();
  const posts = [];
  const cancellations = [];
  const handlerRetries = [];
  const handlerSelections = [];
  const followupPosts = [];
  const handlerHistoryReads = [];
  const incidentHandlerReads = [];
  const handlerCancellations = [];
  const cancellableSelectionID = 'ca69cb47-4533-4d51-9462-ec925c74776f';
  const cancellingAccount = '7c2042ba-7e11-4940-8d0f-16623b6f6775';
  const handlerSelectionID = '034070ee-fa20-4137-af71-0e9ea2d921eb';
  const followupID = '45a742b6-94d8-4630-846e-1a3a211d141d';
  const followupWindow = 'e1e7d859-c6b0-4623-bacb-0f476228e3e4';
  const followupTarget = '581a4bd9-97c1-428e-8a45-8ea45d3719c0';
  const newerSelectionID = 'b4fd3281-418c-43a6-aee9-2f2f5086b7f0';
  const newerBatchID = 'f2ed3e02-517c-4e95-8d89-3b8bdd2ac726';
  const unavailableSelectionID = '5ee76dea-a693-4044-b54d-e07338010f8f';
  const dashboardURL = (selectionID, ownerBatch = batchID) => pagePath + '?' + new URLSearchParams({
    routing_incident: incident, retry_batch: ownerBatch, handler_selection: selectionID,
  }) + '#handler-selection-results';
  const failedInvocation = '4dc7bdc0-9b17-415e-8a61-5ba25c667a20';
  const replayID = '7e3a61dc-1c77-4d9f-9fe8-12377186a8b3';
  const handlerRetry = {
    position: 2, expected_accepted_at: accepted, expected_routing_generation: '9007199254741018',
    expected_invocation_id: failedInvocation, expected_invocation_created_at: observed, expected_replay_generation: '0',
  };
  const reads = [];
  const errors = [];
  let result;
  let handlerProgress;
  let savedFollowup;
  let canCancel = false;
  let canReplay = false;
  const summary = { batch_id: batchID, created_at: observed, item_count: 4, pending_count: 4, waiting_count: 0, queued_count: 0, stopped_count: 0 };

  await context.route(origin + '/**', async route => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.pathname === pagePath) {
      return route.fulfill({ contentType: 'text/html', body: html });
    }
    if (url.pathname === releasePath + '/timeline') {
      return route.fulfill({ json: { deployment_id: deployment, app: 'publisher', phase: 'released', revision: 2, summary: 'Released',
        events: [{ at: accepted, kind: 'event_routing_drift_detected', summary: 'Routing changed', routing_incident_id: incident }] } });
    }
    if (url.pathname === incidentPath + '/impact') {
      return route.fulfill({ json: { missed_subscriber_count: 1, extra_subscriber_count: 0, unverified_count: 0, examined_count: 3, coverage: 'complete', findings: [] } });
    }
    if (url.pathname === incidentPath + '/recovery/status') {
      reads.push(url.search);
      const busyStatus = { ...busy, retry: undefined, retry_batch_id: batchID };
      const items = url.searchParams.has('after') ? [older] :
        result ? [busyStatus, untouched, readOnly] : [stale, queued, expired, busy, untouched, readOnly];
      return route.fulfill({ json: { incident_id: incident, observed_at: observed, items, next_cursor: url.searchParams.has('after') ? '' : 'older-cursor' } });
    }
    if (url.pathname === endpoint && request.method() === 'POST') {
      posts.push(request.postDataJSON());
      if (posts.length === 1) {
        result = { batch: summary, items: selection.map(({ retry, ...item }) => ({ ...item, acceptance_id: retry.acceptance_id, state: 'pending' })) };
        return route.abort('timedout');
      }
      return route.fulfill({ status: 202, json: result });
    }
    if (url.pathname === endpoint && request.method() === 'GET') {
      return route.fulfill({ json: { batches: result ? [result.batch] : [] } });
    }
    if (url.pathname === endpoint + '/' + batchID) {
      const batch = structuredClone(result);
      if (!canReplay) {
        batch.items.forEach(item => { if (item.delivery) { delete item.delivery.handler_retry; } });
        if (batch.latest_handler_retry) { delete batch.latest_handler_retry.can_cancel; }
      }
      return route.fulfill({ json: { ...batch, can_cancel: canCancel } });
    }
    if (url.pathname === endpoint + '/' + batchID + '/cancel' && request.method() === 'POST') {
      cancellations.push(url.pathname);
      const cancellation = { actor_account_id: '7fe51be1-0629-4b5b-b343-bc758cfce6b9', cancelled_at: observed, cancelled_count: 1 };
      result.batch = { ...result.batch, waiting_count: 0, stopped_count: 3, cancellation };
      Object.assign(result.items[3], { state: 'stopped', cancelled_by_operator: true });
      canCancel = false;
      return route.fulfill({ json: result });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handler' && request.method() === 'POST') {
      handlerRetries.push(request.postDataJSON());
      const delivery = result.items[1].delivery;
      delete delivery.handler_retry;
      delivery.handler_replay = { invocation_id: replayID, execution: { state: 'queued' } };
      return route.fulfill({ status: 202, json: result });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handlers' && request.method() === 'GET') {
      const after = url.searchParams.get('after');
      handlerHistoryReads.push(after);
      if (after === newerSelectionID) {
        return route.fulfill({ json: { selections: [{
          selection_id: handlerSelectionID, status: 'finished', created_at: accepted,
          item_count: handlerProgress.items.length, counts: handlerProgress.counts, dashboard_url: dashboardURL(handlerSelectionID),
        }] } });
      }
      return route.fulfill({ json: { selections: [{
        selection_id: newerSelectionID, status: 'in_progress', created_at: observed, item_count: 1, dashboard_url: dashboardURL(newerSelectionID),
      }], next_cursor: newerSelectionID } });
    }
    if (url.pathname === incidentPath + '/recovery/retry-handlers' && request.method() === 'GET') {
      const filter = url.searchParams.get('filter');
      const after = url.searchParams.get('after');
      incidentHandlerReads.push([filter, after]);
      const failed = {
        selection_id: handlerSelectionID, batch_id: batchID, status: 'finished', created_at: accepted,
        item_count: handlerProgress.items.length, counts: handlerProgress.counts, dashboard_url: dashboardURL(handlerSelectionID),
      };
      const running = {
        selection_id: newerSelectionID, batch_id: newerBatchID, status: 'in_progress', created_at: observed,
        item_count: 1, dashboard_url: dashboardURL(newerSelectionID, newerBatchID),
      };
      if (filter === 'failed') {
        return route.fulfill({ json: after === newerSelectionID ? { selections: [failed] } :
          { selections: [], next_cursor: newerSelectionID } });
      }
      if (filter === 'needs_attention') {
        return route.fulfill({ json: { selections: [{ ...failed, needs_attention_count: 1 }] } });
      }
      if (filter === 'unavailable') {
        return route.fulfill({ json: { selections: [{
          selection_id: unavailableSelectionID, batch_id: newerBatchID, status: 'finished', created_at: observed,
          item_count: 1, counts: { total: 1, succeeded: 0, failed: 0, cancelled: 0, skipped: 0, unavailable: 1 },
          dashboard_url: dashboardURL(unavailableSelectionID, newerBatchID),
        }] } });
      }
      return route.fulfill({ json: { selections: filter === 'in_progress' ? [running] : [running, failed] } });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handlers' && request.method() === 'POST') {
      const body = request.postDataJSON();
      handlerSelections.push(body);
      if (handlerSelections.length === 1) {
        result.latest_handler_retry = {
          selection_id: handlerSelectionID, created_at: observed,
          items: body.items.map(item => ({ position: item.position, state: 'pending' })),
        };
        return route.abort('timedout');
      }
      return route.fulfill({ status: 202, json: result.latest_handler_retry });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handlers/' + handlerSelectionID && request.method() === 'GET') {
      return route.fulfill({ json: handlerProgress });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handlers/' + followupID && request.method() === 'GET') {
      return route.fulfill({ json: savedFollowup });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handlers/' + handlerSelectionID + '/follow-up') {
      if (request.method() === 'GET') {
        return route.fulfill({ json: { target_window_id: followupWindow, target_deployment_id: followupTarget, can_confirm: true, items: [
          { position: 1, eligible: true }, { position: 2, eligible: false, reason: 'receipt_unavailable' },
          { position: 3, eligible: false, reason: 'outcome_not_retryable' },
        ] } });
      }
      followupPosts.push(request.postDataJSON());
      if (followupPosts.length === 1) { return route.abort('timedout'); }
      result.latest_handler_retry = {
        selection_id: followupID, parent_selection_id: handlerSelectionID, target_deployment_id: followupTarget, created_at: observed,
        receipt_protection_until: protectionDeadline,
        items: [{ position: 1, state: 'pending', outcome: 'in_progress' }],
      };
      return route.fulfill({ status: 202, json: result.latest_handler_retry });
    }
    if (url.pathname === endpoint + '/' + batchID + '/retry-handlers/' + cancellableSelectionID + '/cancel' && request.method() === 'POST') {
      handlerCancellations.push(url.pathname);
      const selection = result.latest_handler_retry;
      delete selection.can_cancel;
      selection.cancellation = { actor_account_id: cancellingAccount, cancelled_at: observed, cancelled_count: 2 };
      selection.items[1] = { position: 3, state: 'skipped', cancelled_by_operator: true };
      selection.items[2] = { position: 4, state: 'skipped', cancelled_by_operator: true };
      return route.fulfill({ json: selection });
    }
    return route.fulfill({ status: 404 });
  });

  const openStatus = async () => {
    const page = await context.newPage();
    await page.clock.install();
    page.on('pageerror', error => errors.push(error.message));
    await page.goto(origin + pagePath);
    await page.getByText('Delivery impact', { exact: true }).click();
    await page.getByText('Approved recovery status', { exact: true }).click();
    return page;
  };
  const select = (page, item) => page.getByRole('checkbox', { name: 'Select ledger/' + item.event_id + ' for retry' });
  const page = await openStatus();
  await page.getByRole('checkbox', { name: 'Retryable routing failures only' }).check();
  await select(page, stale).waitFor();
  assert.equal(await select(page, readOnly).count(), 0);
  const submit = page.getByRole('button', { name: /^Retry selected/ });
  assert.equal(await submit.isDisabled(), true);
  for (const item of selection) { await select(page, item).check(); }
  assert.equal(await submit.innerText(), 'Retry selected (4)');

  page.once('dialog', dialog => dialog.dismiss());
  await submit.click();
  assert.deepEqual(posts, []);
  const dialogs = [];
  page.on('dialog', async dialog => { dialogs.push(dialog.message()); await dialog.accept(); });
  await submit.click();
  await page.getByText(/Could not confirm the retry batch/).waitFor();
  assert.equal(posts.length, 1);
  assert.match(posts[0].idempotency_key, /^[0-9a-f-]{36}$/);
  assert.deepEqual(posts[0].items, selection.map(item => item.retry));
  assert.deepEqual(dialogs, ['Retry routing for 4 selected items in their original backfills?']);
  assert.equal(await submit.isDisabled(), true);
  await page.getByRole('button', { name: 'Resend retry batch' }).click();
  await page.getByText('Retry batch saved.', { exact: true }).waitFor();
  assert.deepEqual(posts, [posts[0], posts[0]]);
  await page.close();

  result.batch = { ...summary, pending_count: 0, waiting_count: 1, queued_count: 1, stopped_count: 2 };
  Object.assign(result.items[0], { state: 'stopped', reason: 'attempt_changed' });
  Object.assign(result.items[1], { state: 'queued', delivery: {
    routing_generation: '9007199254741018', status: 'handler_pending', routing_state: 'enqueued', execution: { state: 'running' },
  } });
  Object.assign(result.items[2], { state: 'stopped', reason: 'receipt_expired' });
  Object.assign(result.items[3], { state: 'waiting' });
  const reopened = await openStatus();
  await reopened.getByText('Retry batches', { exact: true }).click();
  await reopened.getByRole('button', { name: /^Open retry batch from/ }).click();
  await reopened.getByText(/4 items · 0 pending · 1 waiting · 1 queued · 2 stopped/).waitFor();
  const results = reopened.getByRole('list', { name: 'Routing retry results' });
  const resultRows = await results.getByRole('listitem').allTextContents();
  assert.equal(resultRows.length, 4);
  assert.match(resultRows[0], /ledger\/stale.*Stopped · attempt changed/);
  assert.match(resultRows[1], /ledger\/ready.*Routing requeued/);
  assert.match(resultRows[1], /Subscriber running/);
  assert.match(resultRows[2], /ledger\/expired.*Stopped · receipt expired/);
  assert.match(resultRows[3], /ledger\/busy.*Waiting for backfill capacity/);
  assert.equal(await results.getByRole('link', { name: 'Backfill item for ledger/ready' }).getAttribute('href'), queued.item_url);
  assert.equal(await select(reopened, busy).count(), 0);

  const cancel = reopened.getByRole('button', { name: 'Cancel remaining retries' });
  assert.equal(await cancel.count(), 0);
  canCancel = true;
  await reopened.getByRole('button', { name: /^Open retry batch from/ }).click();
  await cancel.waitFor();
  reopened.once('dialog', dialog => dialog.dismiss());
  await cancel.click();
  assert.deepEqual(cancellations, []);
  let confirmation;
  reopened.once('dialog', async dialog => { confirmation = dialog.message(); await dialog.accept(); });
  await cancel.click();
  await reopened.getByText('1 cancelled · 1 already queued.', { exact: true }).waitFor();
  assert.equal(confirmation, 'Cancel 1 remaining retry in this batch?');
  assert.deepEqual(cancellations, [endpoint + '/' + batchID + '/cancel']);
  await results.getByText('ledger/busy · Cancelled by operator', { exact: false }).waitFor();
  await results.getByText('ledger/ready · Routing requeued', { exact: false }).waitFor();
  await reopened.getByText(/1 cancelled by account 7fe51be1/).waitFor();
  assert.equal(await cancel.count(), 0);
  await select(reopened, untouched).waitFor();
  result.items[1].delivery = { ...result.items[1].delivery, status: 'handler_terminal', execution: { state: 'failed' }, handler_retry: handlerRetry };
  await reopened.clock.fastForward(16000);
  await results.getByText(/ledger\/ready.*Subscriber failed/).waitFor();
  const retryHandler = reopened.getByRole('button', { name: 'Retry handler for ledger/ready' });
  assert.equal(await retryHandler.count(), 0);
  assert.equal(await reopened.getByRole('checkbox', { name: 'Select handler for ledger/ready' }).count(), 0);
  canReplay = true;
  await reopened.getByRole('button', { name: /^Open retry batch from/ }).click();
  await retryHandler.click();
  const readyResult = results.getByRole('listitem').filter({ hasText: 'ledger/ready' });
  await readyResult.filter({ hasText: /Subscriber failed.*Handler replay queued/ }).waitFor();
  const replayLink = readyResult.getByRole('link', { name: 'Handler replay for ledger/ready' });
  assert.equal(await replayLink.getAttribute('href'), '/v1/invocations/' + replayID);
  assert.deepEqual(handlerRetries, [handlerRetry]);
  assert.equal(await retryHandler.count(), 0);
  result.items[1].delivery.handler_replay.execution.state = 'succeeded';
  await reopened.clock.fastForward(16000);
  await readyResult.filter({ hasText: /Subscriber failed.*Handler replay succeeded/ }).waitFor();

  const selectedHandlers = [
    { ...handlerRetry, position: 1, expected_invocation_id: '8c496b1f-ec84-4900-8e9f-50032bfd1e6b' },
    { ...handlerRetry, position: 3, expected_invocation_id: '1b6fd7e0-20b3-4f6d-8494-1aadc4a55562' },
  ];
  for (const retry of selectedHandlers) {
    Object.assign(result.items[retry.position - 1], { state: 'queued', reason: undefined, delivery: {
      routing_generation: retry.expected_routing_generation, status: 'handler_terminal', routing_state: 'enqueued',
      execution: { state: 'failed' }, handler_retry: retry,
    } });
  }
  await reopened.getByRole('button', { name: /^Open retry batch from/ }).click();
  await reopened.getByRole('checkbox', { name: 'Select handler for ledger/stale' }).check();
  await reopened.getByRole('checkbox', { name: 'Select handler for ledger/expired' }).check();
  let handlerConfirmation;
  reopened.once('dialog', async dialog => { handlerConfirmation = dialog.message(); await dialog.accept(); });
  await reopened.getByRole('button', { name: 'Retry selected handlers (2)', exact: true }).click();
  await reopened.getByText(/Could not confirm the handler selection/).waitFor();
  assert.equal(handlerConfirmation, 'Retry 2 selected subscriber handlers?');
  assert.deepEqual(handlerSelections[0].items, selectedHandlers);
  assert.match(handlerSelections[0].idempotency_key, /^[0-9a-f-]{36}$/);
  await reopened.getByRole('button', { name: 'Resend handler selection' }).click();
  await reopened.getByText('Handler retry selection saved.', { exact: true }).waitFor();
  await results.getByText(/ledger\/expired.*Handler retry pending/).waitFor();
  assert.deepEqual(handlerSelections, [handlerSelections[0], handlerSelections[0]]);
  const queuedReplay = '47f63517-5ac3-4d7a-8a6f-1f19c10a8151';
  const olderReplay = '96536a24-5dab-4561-9da8-bb184d1a06d7';
  handlerProgress = { ...result.latest_handler_retry,
    counts: { total: 3, succeeded: 0, failed: 2, cancelled: 0, skipped: 1, unavailable: 0 },
    items: [
      { position: 1, state: 'queued', outcome: 'failed', replay_invocation_id: queuedReplay,
        replay_execution: { state: 'failed', source: 'recovery_result' } },
      { position: 2, state: 'already_linked', outcome: 'failed', replay_invocation_id: olderReplay,
        replay_execution: { state: 'expired', source: 'recovery_result' } },
      { position: 3, state: 'skipped', outcome: 'skipped', reason: 'attempt_changed' },
    ],
  };
  // A newer selection from another operator must not replace the one being followed.
  result.latest_handler_retry = {
    selection_id: newerSelectionID, created_at: observed,
    items: [{ position: 1, state: 'already_linked', replay_invocation_id: queuedReplay }],
  };
  delete result.items[0].delivery.handler_retry;
  delete result.items[2].delivery.handler_retry;
  result.items[0].delivery.handler_replay = { invocation_id: queuedReplay, execution: { state: 'succeeded' } };
  await reopened.clock.fastForward(16000);
  await results.getByText(/Handler retry skipped · receipt or invocation changed/).waitFor();
  await results.getByText(/Handler replay queued by selection/).waitFor();
  assert.equal(await results.getByRole('link', { name: 'Handler replay for ledger/stale' }).getAttribute('href'), '/v1/invocations/' + queuedReplay);

  const exact = await openStatus();
  await exact.getByText('Retry batches', { exact: true }).click();
  await exact.getByRole('button', { name: /^Open retry batch from/ }).click();
  await exact.getByText('Handler retry history', { exact: true }).click();
  await exact.getByText(/1 selected · In progress/).waitFor();
  await exact.getByRole('button', { name: 'Older handler retries', exact: true }).click();
  const oldEntry = exact.getByRole('list', { name: 'Saved handler retry selections' })
    .getByRole('listitem').filter({ hasText: /3 selected · 0 succeeded · 2 failed/ });
  assert.equal(await oldEntry.getByRole('link').getAttribute('href'), dashboardURL(handlerSelectionID));
  assert.deepEqual(handlerHistoryReads, [null, newerSelectionID]);
  await exact.getByText('Incident handler retry selections', { exact: true }).click();
  const incidentSelections = exact.getByRole('list', { name: 'Handler retry selections across this incident' });
  const filter = exact.getByRole('combobox', { name: 'Filter handler retry selections' });
  await incidentSelections.getByText('Batch ' + newerBatchID, { exact: false }).waitFor();
  assert.equal(await incidentSelections.getByRole('listitem').count(), 2);
  await filter.selectOption({ label: 'In progress' });
  await incidentSelections.getByText('In progress', { exact: false }).waitFor();
  await incidentSelections.getByText('Batch ' + batchID, { exact: false }).waitFor({ state: 'hidden' });
  assert.equal(await incidentSelections.getByRole('listitem').count(), 1);
  await filter.selectOption({ label: 'Outcome unavailable' });
  await incidentSelections.getByText(/1 unavailable.*Batch/).waitFor();
  assert.equal(await incidentSelections.getByRole('listitem').count(), 1);
  await filter.selectOption({ label: 'Has failures' });
  await exact.getByText('No matches on this page. Search older selections.', { exact: true }).waitFor();
  await exact.getByRole('button', { name: 'Older incident handler retries', exact: true }).click();
  const oldIncidentRow = incidentSelections.getByRole('listitem').filter({ hasText: /3 selected · 0 succeeded · 2 failed/ });
  assert.match(await oldIncidentRow.innerText(), new RegExp('Batch ' + batchID));
  await oldIncidentRow.getByRole('link').click();
  assert.deepEqual(incidentHandlerReads, [[null, null], ['in_progress', null], ['unavailable', null], ['failed', null], ['failed', newerSelectionID]]);
  assert.equal(new URL(exact.url()).searchParams.get('handler_selection'), handlerSelectionID);
  const linkedResults = exact.getByRole('region', { name: 'Handler retry results' });
  await linkedResults.getByText(/3 selected · 0 succeeded · 2 failed · 0 cancelled · 1 skipped · 0 unavailable/).waitFor();
  const linkedRows = linkedResults.getByRole('list', { name: 'Routing retry results' }).getByRole('listitem');
  assert.equal(await linkedRows.count(), 4);
  await linkedResults.getByRole('checkbox', { name: 'Failed only', exact: true }).check();
  assert.equal(await linkedRows.count(), 2);
  assert.match(await linkedRows.nth(0).innerText(), /ledger\/stale.*Handler replay failed/);
  assert.match(await linkedRows.nth(1).innerText(), /ledger\/ready.*Handler replay expired/);
  assert.equal(await linkedRows.nth(1).getByRole('link', { name: 'Handler replay for ledger/ready' }).getAttribute('href'), '/v1/invocations/' + olderReplay);
  await linkedResults.getByRole('checkbox', { name: 'Failed only', exact: true }).uncheck();
  assert.equal(await linkedRows.count(), 4);
  const latestBeforeFollowup = result.latest_handler_retry;
  await linkedResults.getByRole('button', { name: 'Retry failed replays', exact: true }).click();
  const followupPreview = linkedResults.getByRole('region', { name: 'Follow-up retry preview' });
  await followupPreview.getByText(/1 replay eligible · Subscriber release/).waitFor();
  assert.equal(await followupPreview.getByRole('link').getAttribute('href'), '/dashboard/releases/' + followupTarget);
  await followupPreview.getByText(/ledger\/ready · The original receipt is expired or unavailable/).waitFor();
  await followupPreview.getByText(/ledger\/expired · Only confirmed failures or dead letters can be retried/).waitFor();
  const protectReceipts = followupPreview.getByRole('checkbox', { name: 'Protect receipts', exact: true });
  assert.equal(await protectReceipts.isChecked(), false);
  await protectReceipts.check();
  await followupPreview.getByRole('button', { name: 'Queue 1 follow-up replay', exact: true }).click();
  assert.equal(await protectReceipts.isDisabled(), true);
  await followupPreview.getByRole('button', { name: 'Resend follow-up selection', exact: true }).click();
  await linkedResults.getByText('Follow-up selection saved.', { exact: true }).waitFor();
  await linkedResults.getByText(/Receipt protection deadline/).waitFor();
  await linkedRows.filter({ hasText: /ledger\/stale.*Handler retry pending/ }).waitFor();
  assert.equal(followupPosts.length, 2);
  assert.deepEqual(followupPosts[0], followupPosts[1]);
  assert.equal(followupPosts[0].target_window_id, followupWindow);
  assert.deepEqual(followupPosts[0].positions, [1]);
  assert.equal(followupPosts[0].protect_receipts, true);
  result.latest_handler_retry = latestBeforeFollowup;
  await exact.close();

  const nextAttempt = '2026-12-02T10:59:50Z';
  savedFollowup = {
    selection_id: followupID, parent_selection_id: handlerSelectionID, target_deployment_id: followupTarget, created_at: observed,
    receipt_protection_until: protectionDeadline,
    items: [
      { position: 1, state: 'waiting', outcome: 'in_progress', wait_reason: 'delivery_capacity',
        capacity_wait_scope: 'app', capacity_wait_started_at: '2026-12-02T10:56:25Z',
        last_attempt_trigger: 'slot_release', last_attempt_at: '2026-12-02T10:59:10Z',
        next_attempt_at: nextAttempt, receipt_protection_until: protectionDeadline },
      { position: 2, state: 'waiting', outcome: 'in_progress', wait_reason: 'retry_backoff', next_attempt_at: nextAttempt },
      { position: 3, state: 'waiting', outcome: 'in_progress', wait_reason: 'delivery_capacity',
        next_attempt_at: nextAttempt, receipt_protection_until: protectionDeadline },
    ],
  };
  const warningPage = await context.newPage();
  await warningPage.clock.install({ time: new Date('2026-12-02T10:59:35Z') });
  warningPage.on('pageerror', error => errors.push(error.message));
  const warningURL = new URL(dashboardURL(followupID), origin);
  warningURL.searchParams.set('protected_waiting', 'true');
  await warningPage.goto(warningURL.href);
  const warningResults = warningPage.getByRole('region', { name: 'Handler retry results' });
  const warningRows = warningResults.getByRole('list', { name: 'Routing retry results' }).getByRole('listitem');
  const protectedWaiting = warningResults.getByRole('checkbox', { name: 'Protected and waiting', exact: true });
  await warningRows.filter({ hasText: /ledger\/stale.*Waiting on app capacity for 3 minutes.*Next attempt.*Receipt protected until.*Last attempt.*\(slot release\)/ }).waitFor();
  await warningRows.filter({ hasText: /ledger\/expired.*Waiting for delivery capacity.*Next attempt.*Receipt protected until/ }).waitFor();
  assert.equal(await protectedWaiting.isChecked(), true);
  assert.equal(await warningRows.count(), 2);
  await protectedWaiting.uncheck();
  await warningRows.filter({ hasText: /ledger\/ready.*Waiting to retry after a temporary error.*Next attempt/ }).waitFor();
  await warningResults.getByRole('checkbox', { name: 'Failed only', exact: true }).check();
  await protectedWaiting.check();
  assert.equal(await warningResults.getByRole('checkbox', { name: 'Failed only', exact: true }).isChecked(), false);
  savedFollowup.items[0] = { position: 1, state: 'queued', outcome: 'in_progress' };
  await warningPage.clock.fastForward(16000);
  await warningRows.filter({ hasText: /ledger\/stale/ }).waitFor({ state: 'hidden' });
  await warningRows.filter({ hasText: /ledger\/expired.*Receipt protected until/ }).waitFor();
  assert.equal(await warningRows.count(), 1);
  // Keep serving the previous snapshot to exercise the dashboard's deadline.
  await warningPage.clock.fastForward(10000);
  await warningRows.getByText('No protected retries are waiting.', { exact: true }).waitFor();
  assert.equal(await protectedWaiting.isChecked(), true);
  await warningPage.close();

  const followupSuccessReplayID = '1d36fab7-4cdc-4b57-aa34-5fdab67bc601';
  savedFollowup = {
    selection_id: followupID, parent_selection_id: handlerSelectionID, target_deployment_id: followupTarget, created_at: observed,
    receipt_protection_until: protectionDeadline,
    counts: { total: 1, succeeded: 1, failed: 0, cancelled: 0, skipped: 0, unavailable: 0 },
    items: [{ position: 1, state: 'queued', outcome: 'succeeded', replay_invocation_id: followupSuccessReplayID,
      replay_execution: { state: 'succeeded', source: 'recovery_result' } }],
  };
  handlerProgress.items[0].recovery = {
    status: 'recovered', followup_selection_id: followupID, followup_replay_invocation_id: followupSuccessReplayID,
    followup_dashboard_url: dashboardURL(followupID),
  };
  handlerProgress.items[1].recovery = { status: 'needs_attention' };
  const attentionPage = await openStatus();
  await attentionPage.getByText('Incident handler retry selections', { exact: true }).click();
  const attentionList = attentionPage.getByRole('list', { name: 'Handler retry selections across this incident' });
  await attentionList.getByText(/3 selected.*2 failed/).waitFor();
  await attentionPage.getByRole('combobox', { name: 'Filter handler retry selections' }).selectOption({ label: 'Needs attention' });
  const attentionEntry = attentionList.getByRole('listitem').filter({ hasText: /1 needs attention/ });
  await attentionEntry.getByRole('link').click();
  assert.deepEqual(incidentHandlerReads.slice(-2), [[null, null], ['needs_attention', null]]);
  assert.equal(new URL(attentionPage.url()).searchParams.get('needs_attention'), 'true');
  const attentionResults = attentionPage.getByRole('region', { name: 'Handler retry results' });
  const attentionRows = attentionResults.getByRole('list', { name: 'Routing retry results' }).getByRole('listitem');
  const attentionOnly = attentionResults.getByRole('checkbox', { name: 'Needs attention only', exact: true });
  await attentionRows.filter({ hasText: /ledger\/ready.*Needs attention/ }).waitFor();
  assert.equal(await attentionOnly.isChecked(), true);
  assert.equal(await attentionRows.count(), 1);
  await attentionOnly.uncheck();
  const recoveredRow = attentionRows.filter({ hasText: /ledger\/stale.*Recovered/ });
  await recoveredRow.getByRole('link', { name: 'View follow-up for ledger/stale' }).click();
  assert.equal(new URL(attentionPage.url()).searchParams.get('handler_selection'), followupID);
  await attentionPage.getByText(/Receipt protection deadline/).waitFor();
  await attentionResults.getByText(/1 selected · 1 succeeded/).waitFor();
  await attentionRows.filter({ hasText: /ledger\/stale.*Handler replay succeeded/ }).waitFor();
  await attentionPage.close();

  await select(reopened, untouched).check();
  await reopened.getByRole('button', { name: 'Next recovery page' }).click();
  await select(reopened, older).waitFor();
  assert.equal(await select(reopened, older).isChecked(), false);
  assert.equal(await reopened.getByRole('button', { name: /^Retry selected/ }).isDisabled(), true);
  assert.equal(reads.at(-1), '?after=older-cursor');
  assert.equal(posts.length, 2);
  await reopened.close();
  const cancelledHistory = await openStatus();
  await cancelledHistory.getByText('Retry batches', { exact: true }).click();
  await cancelledHistory.getByRole('button', { name: /^Open retry batch from .*1 cancelled/ }).click();
  await cancelledHistory.getByText(/ledger\/busy · Cancelled by operator/).waitFor();
  await cancelledHistory.getByRole('list', { name: 'Routing retry results' }).getByRole('listitem')
    .filter({ hasText: /ledger\/ready.*Subscriber failed.*Handler replay succeeded/ }).waitFor();
  await cancelledHistory.getByText(/Handler replay already linked/).waitFor();

  result.latest_handler_retry = {
    selection_id: cancellableSelectionID, created_at: observed, can_cancel: true,
    items: [{ position: 1, state: 'queued', replay_invocation_id: queuedReplay },
            { position: 3, state: 'pending' }, { position: 4, state: 'waiting' }],
  };
  Object.assign(result.items[3], { state: 'queued', cancelled_by_operator: undefined, delivery: {
    routing_generation: handlerRetry.expected_routing_generation, status: 'handler_terminal', routing_state: 'enqueued',
    execution: { state: 'failed' },
  } });
  const cancelHandlers = cancelledHistory.getByRole('button', { name: 'Cancel remaining handler retries', exact: true });
  const reopenBatch = cancelledHistory.getByRole('button', { name: /^Open retry batch from/ });
  canReplay = false;
  await reopenBatch.click();
  await cancelledHistory.getByText(/Handler retry waiting/).waitFor();
  assert.equal(await cancelHandlers.count(), 0);
  canReplay = true;
  await reopenBatch.click();
  await cancelHandlers.waitFor();
  cancelledHistory.once('dialog', dialog => dialog.dismiss());
  await cancelHandlers.click();
  assert.deepEqual(handlerCancellations, []);
  let cancelHandlerConfirmation;
  cancelledHistory.once('dialog', async dialog => {
    cancelHandlerConfirmation = dialog.message();
    await dialog.accept();
  });
  await cancelHandlers.click();
  await cancelledHistory.getByText('2 handler retries cancelled · 1 replay already linked.', { exact: true }).waitFor();
  assert.equal(cancelHandlerConfirmation, 'Cancel 2 remaining handler retries?');
  assert.deepEqual(handlerCancellations, [endpoint + '/' + batchID + '/retry-handlers/' + cancellableSelectionID + '/cancel']);
  const savedResults = cancelledHistory.getByRole('list', { name: 'Routing retry results' });
  assert.equal(await savedResults.getByText(/Handler retry cancelled by operator/).count(), 2);
  assert.equal(await savedResults.getByRole('link', { name: 'Handler replay for ledger/stale' }).getAttribute('href'), '/v1/invocations/' + queuedReplay);
  assert.equal(await cancelHandlers.count(), 0);
  await reopenBatch.click();
  await cancelledHistory.getByText(new RegExp('2 cancelled by account ' + cancellingAccount)).waitFor();
  assert.equal(await savedResults.getByText(/Handler retry cancelled by operator/).count(), 2);
  assert.deepEqual(cancellations, [endpoint + '/' + batchID + '/cancel']);
  assert.deepEqual(errors, []);
});
