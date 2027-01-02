import { anthropic, defineAgent, defineTool } from '@gregale/sdk-node/preview/agents';
import { z } from 'zod';
import { findOrder } from './orders.ts';

const lookupOrder = defineTool({
  name: 'lookup_order',
  description: 'Looks up an order by its number, such as A-1001.',
  inputSchema: z.object({ id: z.string() }),
  readOnly: true, // it changes nothing, so it also runs in test cases
  run: async ({ id }) => (await findOrder(id)) ?? { error: `there is no order ${id}` },
});

export default defineAgent({
  description: 'Answers questions about orders',
  model: anthropic({ model: 'claude-sonnet-5-6', maxTokens: 1024 }),
  system: 'You answer questions about orders. Look the order up first, and never guess. Set found to false when the order does not exist.',
  tools: [lookupOrder],
  prompt: (inputs: { question: string }) => inputs.question,
  output: z.object({ answer: z.string(), found: z.boolean() }),
  timeout: '2m',
  budgetUsd: '0.10', // what one run's model calls may cost
  // Each test is a real run that you pay for. A new version of the agent goes
  // live only when they pass.
  tests: [
    {
      name: 'finds-an-order',
      inputs: { question: 'Who delivers order A-1001?' },
      expect: [{ pointer: '/found', equals: true }, { pointer: '/answer', contains: 'DHL' }],
    },
    {
      name: 'does-not-invent-an-order',
      inputs: { question: 'Where is order A-9999?' },
      expect: [{ pointer: '/found', equals: false }],
    },
  ],
});
