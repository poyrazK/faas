// Called in a fresh Node process per invocation to force journal replay.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

const { customModel, defineAgent, defineWorkflow, runAgent, runWorkflowInvocation, sandboxTool } =
  await import(pathToFileURL(process.argv[2]).href);
const apiURL = process.argv[3];
const ref = 'a'.repeat(40);
const model = customModel(({ messages }) => {
  const receipt = messages.find(message => message.role === 'tool');
  const usage = { inputTokens: 100, outputTokens: 10 };
  if (!receipt) {
    return { text: '', stopReason: 'tool_use', usage,
      toolCalls: [{ id: 'a', name: 'sandbox', input: { command: 'test' } }] };
  }
  assert.equal(receipt.is_error, false);
  const result = JSON.parse(receipt.content);
  assert.equal(result.commit, ref);
  assert.equal(result.state, 'succeeded');
  assert.equal(result.exitCode, 0);
  return { text: result.id, stopReason: 'end_turn', toolCalls: [], usage };
});
const agent = defineAgent({
  name: 'checker', model,
  tools: [sandboxTool({
    apiURL, apiKey: 'local-test-only', repository: 'acme/shop', ref,
    commands: { test: ['node', '--test', 'check.test.js'] },
    network: { mode: 'none' }, timeoutSeconds: 30,
  })],
  budget: {
    maxTurns: 2, maxToolCalls: 1, maxSandboxJobs: 1, maxDuration: '3m',
    maxCostUSD: 0.01, pricing: { inputUSDPerMillionTokens: 2, outputUSDPerMillionTokens: 5 },
  },
});
const flow = defineWorkflow('check', async (_, wf) => {
  const result = await runAgent(wf, agent, 'Run the project test.');
  assert.equal(result.stopReason, 'end_turn');
  assert.equal(result.budget.used.estimatedCostUSD, 0.0005);
  assert.equal(result.budget.used.tokens, 220);
  assert.equal(result.budget.used.sandboxJobs, 1);
  return result.text;
});
const request = JSON.parse(readFileSync(0, 'utf8'));
process.stdout.write(JSON.stringify(await runWorkflowInvocation(flow, request)));
