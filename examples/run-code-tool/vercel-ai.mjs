// Vercel AI SDK, any model provider: node vercel-ai.mjs "your question"
import { anthropic } from '@ai-sdk/anthropic';
import { ToolLoopAgent, isStepCount, tool } from 'ai';
import { pathToFileURL } from 'node:url';
import { description, name, parameters, runCode } from './run-code.mjs';

const agent = new ToolLoopAgent({
  model: anthropic('claude-opus-5-6'),
  instructions: 'Use run_code whenever the answer needs exact computation.',
  stopWhen: isStepCount(10),
  maxOutputTokens: 16_000,
  tools: {
    [name]: tool({
      description,
      inputSchema: parameters,
      execute: (input, { abortSignal }) => runCode(input, { signal: abortSignal }),
    }),
  },
});

export async function ask(question) {
  return (await agent.generate({ prompt: question })).text;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) console.log(await ask(process.argv[2]));
