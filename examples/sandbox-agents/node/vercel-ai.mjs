// Vercel AI SDK, any model provider: node vercel-ai.mjs "your task"
import { anthropic } from '@ai-sdk/anthropic';
import { CommandExitError, Sandbox, SandboxError } from '@gregale/sandbox-e2b';
import { ToolLoopAgent, isStepCount, tool } from 'ai';
import { pathToFileURL } from 'node:url';
import { z } from 'zod';

// Limits are yours, not the model's.
const COMMAND_MS = 120_000;
const MAX_CHARS = 20_000;

const clip = (text) => text.length <= MAX_CHARS ? text
  : `${text.slice(0, MAX_CHARS / 2)}\n... ${text.length - MAX_CHARS} characters left out ...\n${text.slice(-MAX_CHARS / 2)}`;

// A failed call is an answer the model can act on.
const answer = async (call) => {
  try {
    return clip(await call());
  } catch (err) {
    if (err instanceof SandboxError) return `error: ${err.message}`;
    throw err;
  }
};

export function sandboxTools(sandbox) {
  return {
    run_command: tool({
      description: 'Run a shell command in /workspace and return its exit code and output.',
      inputSchema: z.object({ command: z.string() }),
      execute: ({ command }) => answer(async () => {
        const done = await sandbox.commands.run(command, { cwd: '/workspace', timeoutMs: COMMAND_MS }).catch((err) => {
          if (err instanceof CommandExitError) return err;
          throw err;
        });
        return `exit code ${done.exitCode}${done.error ? `\nerror: ${done.error}` : ''}\nstdout:\n${done.stdout}\nstderr:\n${done.stderr}`;
      }),
    }),
    read_file: tool({
      description: 'Read a text file from /workspace.',
      inputSchema: z.object({ path: z.string() }),
      execute: ({ path }) => answer(() => sandbox.files.read(path)),
    }),
    write_file: tool({
      description: 'Create or replace a text file in /workspace.',
      inputSchema: z.object({ path: z.string(), content: z.string() }),
      execute: ({ path, content }) => answer(async () => {
        await sandbox.files.write(path, content);
        return `wrote ${path}`;
      }),
    }),
  };
}

export async function ask(task, sandbox) {
  const agent = new ToolLoopAgent({
    model: anthropic('claude-opus-5-6'),
    instructions: 'You work in a Linux sandbox. Its files live in /workspace. Write files and run commands there, and check your work by running it.',
    tools: sandboxTools(sandbox),
    stopWhen: isStepCount(30),
  });
  return (await agent.generate({ prompt: task })).text;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  const sandbox = await Sandbox.create('base', { network: 'registries' }); // GREGALE_API_KEY
  try {
    console.log(await ask(process.argv[2], sandbox));
  } finally {
    await sandbox.kill();
  }
}
