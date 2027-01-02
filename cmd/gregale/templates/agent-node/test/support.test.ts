// Runs the agent with a scripted model: no key, no network, no cost.
import assert from 'node:assert/strict';
import test from 'node:test';
import { customModel, runAgentLocally, type ModelTurn } from '@gregale/sdk-node/preview/agents';
import support from '../agents/support.ts';

function scripted(...turns: Partial<ModelTurn>[]) {
  const results: unknown[] = [];
  let turn = 0;
  const model = customModel(({ messages }) => {
    results.push(messages.at(-1));
    return { text: '', toolCalls: [], stopReason: 'end_turn', ...turns[turn++] } as ModelTurn;
  });
  return { model, results };
}

test('the agent answers with what the tool found', async () => {
  const answer = { answer: 'DHL delivers it.', found: true };
  const { model, results } = scripted(
    { toolCalls: [{ id: '1', name: 'lookup_order', input: { id: 'A-1001' } }] },
    { toolCalls: [{ id: '2', name: 'submit_result', input: answer }] },
  );
  const { output } = await runAgentLocally(support, { model, inputs: { question: 'Who delivers order A-1001?' } });
  assert.deepEqual(output, answer);
  assert.match(JSON.stringify(results[1]), /DHL/);
});
