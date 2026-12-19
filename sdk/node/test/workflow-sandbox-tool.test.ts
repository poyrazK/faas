import assert from 'node:assert/strict';
import test from 'node:test';
import {
  anthropic, customModel, defineAgent, defineWorkflow, runAgent, runWorkflowLocally, sandboxTool,
  type Agent, type AgentBudget, type ModelRequest, type ToolCall,
} from '../src/workflows.js';

const runId = '9aec1170-91ed-49aa-a61a-82bcc87ffbe4';
const id = '2f98fd36-648c-437a-a777-404125901315';
const other = '4685a07e-6929-4b57-b873-14542042a92a';
const ref = 'b'.repeat(40);
const source = { repository: 'owner/app', ref, apiKey: 'private-api-key' };
const job = { workflow_run_id: runId, repository: source.repository, id, state: 'running' };
const done = { ...job, state: 'succeeded', exit_code: 0, checkout: { commit_sha: ref }, metadata: 'private-data' };
const commands = { test: ['npm', 'test'], build: ['npm', 'run', 'build'] };
const check = (id: string, command = 'test') => ({ id, name: 'sandbox', input: { command } });
const normal = { id: 't', name: 'read', input: {} };
const pricing = { inputUSDPerMillionTokens: 2, outputUSDPerMillionTokens: 5 };

function example(batches: ToolCall[][], config: Partial<Agent> = {}, replies: (() => object)[] = []) {
  const requests: ModelRequest[] = [];
  const submissions: Array<{ key: string | null; body: Record<string, unknown> }> = [];
  const paths: string[] = [];
  let runs = 0;
  const send: typeof fetch = async (url, init) => {
    paths.push(new URL(String(url)).pathname);
    if (init?.body) submissions.push({ key: new Headers(init.headers).get('Idempotency-Key'), body: JSON.parse(String(init.body)) });
    return Response.json(replies.shift()?.() ?? done);
  };
  const model = customModel(request => {
    const toolCalls = batches[requests.length] ?? [];
    requests.push(request);
    return { text: 'ok', toolCalls, stopReason: toolCalls.length ? 'tool_use' : 'end_turn',
      usage: { inputTokens: 100, outputTokens: 10 } };
  });
  const agent = defineAgent({
    name: 'coder', model, tools: [
      sandboxTool({ ...source, commands, fetch: send, requiresApproval: !!config.approval }),
      { name: 'read', description: '', inputSchema: {}, run: () => ++runs },
    ], ...config,
  });
  const workflow = defineWorkflow('example', (_, wf) => runAgent(wf, agent, 'go'));
  async function execute(events: Record<string, unknown[]> = {}) {
    const result = await runWorkflowLocally(workflow, {}, { runId, events });
    assert.equal(result.status, 'succeeded', result.error);
    assert.doesNotMatch(JSON.stringify([requests, result]), /private-api-key|private-data|npm/);
    assert.ok(result.output);
    return { ...result.output, journal: result.journal, runs, submissions, paths, requests };
  }
  return execute;
}

test('mixed calls keep journal order, recover admission, and expose only verified receipts', async () => {
  const result = await example([[check('a'), normal, check('b', 'build')]], { budget: { maxSandboxJobs: 2 } }, [
    () => { throw new Error('lost response'); }, () => job, () => done,
    () => ({ ...job, id: other }), () => ({ ...job, id: other, state: 'failed', exit_code: 1 }),
  ])({ ['sandbox.job.' + id]: [{}], ['sandbox.job.' + other]: [{ state: 'succeeded' }] });
  const { submissions, journal, requests } = result;
  assert.equal(result.runs, 1);
  assert.equal(requests.length, 2);
  assert.equal(submissions.length, 3);
  assert.equal(submissions[0]!.key, submissions[1]!.key);
  assert.notEqual(submissions[1]!.key, submissions[2]!.key);
  assert.deepEqual(submissions.map(s => s.body.command), [commands.test, commands.test, commands.build]);
  assert.deepEqual(journal.map(s => s.name.replace('agent.coder.', '')), [
    'budget.start', 'turn.1', 'tool.1.1', 'tool.1.0.submit', 'tool.1.0.wait', 'tool.1.0.status',
    'tool.1.2.submit', 'tool.1.2.wait', 'tool.1.2.status', 'turn.2', 'budget.end',
  ]);
  const messages = requests[1]!.messages.slice(-3) as { tool_call_id: string; content: string; is_error: boolean }[];
  assert.deepEqual(messages.map(m => m.tool_call_id), ['a', 't', 'b']);
  assert.equal(JSON.parse(messages[0]!.content).commit, ref);
  assert.equal(JSON.parse(messages[2]!.content).state, 'failed');
  assert.ok(messages[2]!.is_error);
  assert.equal(result.budget?.used.sandboxJobs, 2);
  assert.equal(result.budget?.used.toolCalls, 3);
  assert.deepEqual(journal.at(-1)?.output, result.budget);
});

test('rejects unlisted commands and extra fields before approvals and job submission', async () => {
  const inputs = [{ command: 'toString' }, { command: 'test', ref: 'main' }, { command: ['test'] }, {}, 'test'];
  let notified = 0;
  const result = await example([inputs.map((input, i) => ({ ...check(String(i)), input }))],
    { approval: { notify: () => notified++ } })();
  assert.equal(notified, 0);
  assert.equal(result.paths.length, 0);
  assert.equal(result.requests.length, 2);
  assert.equal(result.budget, undefined);
  assert.throws(() => sandboxTool({ ...source, commands: {} }), /at least one/);
  assert.throws(() => sandboxTool({ ...source, commands: { test: [] } }), /argv/);
  const argv = ['fixed'];
  const tool = sandboxTool({ ...source, commands: { test: argv } });
  argv[0] = 'changed';
  assert.deepEqual(tool.resolve({ command: 'test' })?.command, ['fixed']);
});

test('only an approved sandbox call runs, and both requests reserve capacity', async () => {
  const result = await example([[check('a'), check('b', 'build')]], {
    approval: { notify: () => null }, budget: { maxSandboxJobs: 2, maxDuration: '1m' },
  })({ 'agent.coder.approval.1.1': [{ approved: true }] });
  assert.deepEqual(result.submissions.map(s => s.body.command), [commands.build]);
  assert.equal(result.budget?.used.sandboxJobs, 2);
});

test('sandbox reservations honor worst-case journal size before submission', async () => {
  const result = await example([[check('a')]], { operationBudget: 8 })();
  assert.equal(result.stopReason, 'journal_limit');
  assert.equal(result.paths.length, 0);
});

test('tool and sandbox limits apply across turns and within a batch', async () => {
  const result = await example([[normal], [check('a'), check('b')]], { budget: { maxToolCalls: 2 } })();
  assert.equal(result.stopReason, 'max_tool_calls');
  assert.equal(result.submissions.length, 1);
  assert.equal(result.runs, 1);
  assert.equal(result.budget?.used.toolCalls, 2);
  const blocked = await example([[check('a'), normal]], { budget: { maxSandboxJobs: 0 } })();
  assert.equal(blocked.stopReason, 'max_sandbox_jobs');
  assert.equal(blocked.runs, 0);
  assert.equal(blocked.paths.length, 0);
  const capped = await example([[normal]], { budget: { maxTurns: 1 } })();
  assert.equal(capped.stopReason, 'max_turns');
});

test('token and price limits use cumulative recorded usage before admitting more calls', async () => {
  for (const [budget, reason] of [
    [{ maxTokens: 220, pricing }, 'max_tokens'], [{ maxCostUSD: 0.0005, pricing }, 'max_cost_usd'],
  ] as const) {
    const result = await example([[normal], [check('a')]], { budget })();
    assert.equal(result.stopReason, reason);
    assert.equal(result.budget?.used.tokens, 220);
    assert.equal(result.budget?.used.estimatedCostUSD, 0.0005);
    assert.equal(result.paths.length, 0);
    assert.equal(result.runs, 1);
  }
});

test('missing provider usage stops a metered run without executing tools', async () => {
  const model = anthropic({ apiKey: 'dummy', model: 'fixture', maxTokens: 100, fetch: async () => Response.json({
    content: [{ type: 'tool_use', ...check('a') }], stop_reason: 'tool_use',
  }) });
  const result = await example([], { model, budget: { maxTokens: 20 } })();
  assert.equal(result.stopReason, 'usage_unavailable');
  assert.equal(result.budget?.used.tokens, undefined);
  assert.equal(result.paths.length, 0);
});

test('elapsed time during approval cannot authorize a late sandbox job', async t => {
  t.mock.timers.enable({ apis: ['Date'] });
  const result = await example([[check('a')]], { approval: { notify: () => t.mock.timers.tick(2000) },
    budget: { maxDuration: '1s' } })({ 'agent.coder.approval.1.0': [{ approved: true }] });
  assert.equal(result.stopReason, 'max_duration');
  assert.equal(result.paths.length, 0);
  assert.equal(result.budget?.used.elapsedMs, 2000);
});

test('deadline requests cleanup of active work and prevents subsequent calls', async t => {
  t.mock.timers.enable({ apis: ['Date'] });
  const result = await example([[check('a'), check('b')]], { budget: { maxDuration: '1s' } }, [
    () => job, () => { t.mock.timers.tick(1000); return job; }, () => job,
  ])();
  assert.equal(result.stopReason, 'max_duration');
  assert.equal(result.paths.length, 3);
  assert.match(result.paths[2]!, /\/cancel$/);
  assert.equal(result.requests.length, 1);
  assert.equal(result.submissions.length, 1);
});

test('invalid budgets fail at definition', () => {
  for (const budget of [{ maxTurns: 0 }, { maxCostUSD: 1 }, { maxDuration: 0 }, { maxSandboxJobs: -1 },
    { maxToolCalls: 1.5 }, { maxTokens: NaN }, { pricing: { ...pricing, inputUSDPerMillionTokens: -1 } }] as AgentBudget[]) {
    assert.throws(() => example([], { budget }));
  }
  assert.throws(() => example([], { maxTurns: 1, budget: { maxTurns: 2 } }), /conflicting/);
});

const base64 = (value: string) => Buffer.from(value).toString('base64');

async function diagnostics(responses: object[], maxBytes = 8192, operationBudget?: number) {
  const urls: string[] = [];
  const tool = sandboxTool({ ...source, commands, output: { maxBytes, redact: ['private-data'] }, fetch: async (url, init) => {
    const u = new URL(String(url));
    urls.push(u.pathname + u.search);
    assert.equal(new Headers(init?.headers).get('Authorization'), 'Bearer ' + source.apiKey);
    assert.equal(init?.redirect, 'error');
    const response = responses.shift();
    assert.ok(response);
    return response instanceof Response ? response : Response.json(response);
  } });
  const result = await example([[check('a')]], { tools: [tool], operationBudget })({ ['sandbox.job.' + id]: [{}] });
  const message = result.requests[1]?.messages.at(-1) as { content: string; is_error: boolean } | undefined;
  return { ...result, urls, message };
}

test('diagnostics follow verified completion, are redacted before recording, and survive replay', async () => {
  const failure = { phase: 'command', code: 'nonzero_exit', message: 'failed private-data', next_action: 'check private-api-key' };
  const outcome = { category: 'command', command_status: 'failed', retry_disposition: 'review' };
  const archive = { snapshot_id: other, bytes: 45, entries: 2, sha256: 'a'.repeat(64), key: 'private-data' };
  const result = await diagnostics([job, { ...done, state: 'failed', exit_code: 1, failure, outcome, archive },
    { stdout: base64('build private-data'), stderr: base64('private-api-key: expected 42'), done: true }]);
  assert.deepEqual(result.urls, ['/v1/sandbox-jobs', '/v1/sandbox-jobs/' + id, '/v1/sandbox-jobs/' + id + '/logs']);
  assert.equal(result.journal.filter(s => s.name.endsWith('.logs')).length, 1);
  assert.equal(result.message?.is_error, true);
  const receipt = JSON.parse(result.message!.content);
  assert.equal(receipt.failure, 'nonzero_exit');
  assert.equal(receipt.exitCode, 1);
  assert.deepEqual(receipt.failureInfo, { phase: 'command', message: 'failed [redacted]', nextAction: 'check [redacted]' });
  assert.deepEqual(receipt.outcome, { category: 'command', commandStatus: 'failed', retryDisposition: 'review' });
  assert.deepEqual(receipt.archive, { snapshotId: other, bytes: 45, entries: 2, sha256: archive.sha256 });
  assert.deepEqual(receipt.output, { stdout: 'build [redacted]', stderr: '[redacted]: expected 42', truncated: false });
});

test('bounded output preserves stderr under noisy stdout, JSON escapes and multibyte text', async () => {
  const result = await diagnostics([done, { stdout: base64('🐈'.repeat(12288)), stderr: null, done: false },
    { stdout: null, stderr: base64('x\nx'), done: true }], 13);
  assert.match(result.urls.at(-1)!, /logs\?stdout_offset=2147483647$/);
  assert.deepEqual(JSON.parse(result.message!.content).output, { stdout: '🐈🐈', stderr: 'x\nx', truncated: true });
  const control = await diagnostics([done, { stdout: base64('\0'.repeat(4096)), stderr: null, done: true }], 12288);
  assert.equal(JSON.parse(control.message!.content).output.stdout.length, 2048);
  assert.ok(Buffer.byteLength(control.message!.content) <= 16384);
});

test('bad logs cannot invalidate a successful job, and a bad receipt never fetches logs', async () => {
  for (const response of [new Response('private-data', { status: 500 }), { stdout: '???', stderr: null, done: true }]) {
    const result = await diagnostics([done, response]);
    assert.equal(result.message?.is_error, false);
    assert.deepEqual(JSON.parse(result.message!.content).output, { unavailable: true });
  }
  const mismatch = await diagnostics([job, { ...done, workflow_run_id: other }]);
  assert.equal(mismatch.message?.is_error, true);
  assert.ok(!mismatch.urls.some(url => url.includes('/logs')));
});

test('opt-in logs reserve an extra operation before dispatch', async () => {
  const result = await diagnostics([], 2048, 9);
  assert.equal(result.stopReason, 'journal_limit');
  assert.equal(result.urls.length, 0);
});
