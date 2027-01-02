// Asks the deployed agent, as your own server would:
//   GREGALE_API_KEY=... node ask.ts "Who delivers order A-1001?"
import { agentClient } from '@gregale/sdk-node/preview/agents';
import type support from './agents/support.ts';

const question = process.argv[2] ?? 'Who delivers order A-1001?';
const { output, runId } = await agentClient<typeof support>('support').run({ question });
console.log(output.answer); // typed by the agent's output schema
console.error(`Details: gregale agent run get ${runId}`);
