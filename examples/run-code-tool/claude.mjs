// Claude with the Anthropic SDK: node claude.mjs "your question"
import Anthropic from '@anthropic-ai/sdk';
import { betaZodTool } from '@anthropic-ai/sdk/helpers/beta/zod';
import { pathToFileURL } from 'node:url';
import { description, name, parameters, runCode } from './run-code.mjs';

const tool = betaZodTool({
  name,
  description,
  inputSchema: parameters,
  run: (input, context) => runCode(input, { signal: context?.signal }),
});

export async function ask(question) {
  const message = await new Anthropic().beta.messages.toolRunner({
    model: 'claude-opus-5-6',
    max_tokens: 16_000,
    max_iterations: 10,
    output_config: { effort: 'medium' },
    // If a safety check declines the request, another Claude model answers it.
    betas: ['server-side-fallback-2026-07-01'],
    fallbacks: 'default',
    tools: [tool],
    messages: [{ role: 'user', content: question }],
  });
  if (message.stop_reason !== 'end_turn') throw new Error(`Claude stopped early: ${message.stop_reason}`);
  return message.content.filter((block) => block.type === 'text').map((block) => block.text).join('');
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) console.log(await ask(process.argv[2]));
