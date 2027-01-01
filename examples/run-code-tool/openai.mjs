// OpenAI with the Agents SDK: node openai.mjs "your question"
import { Agent, run, tool } from '@openai/agents';
import { pathToFileURL } from 'node:url';
import { description, name, parameters, runCode } from './run-code.mjs';

const agent = new Agent({
  name: 'Analyst',
  instructions: 'Use run_code whenever the answer needs exact computation.',
  tools: [tool({
    name,
    description,
    parameters,
    execute: (input, _context, details) => runCode(input, { signal: details?.signal }),
  })],
});

export async function ask(question) {
  return (await run(agent, question, { maxTurns: 10 })).finalOutput;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) console.log(await ask(process.argv[2]));
