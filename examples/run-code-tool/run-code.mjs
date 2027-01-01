// The run_code tool itself. Each agent SDK file next to this one wraps it.
import { createClient } from '@gregale/sdk-node/preview';
import { z } from 'zod';

export const name = 'run_code';

export const description = `Run one piece of Python or Node.js code in a fresh isolated microVM.
Use it for exact arithmetic, parsing, data transformation and checking an algorithm.
Python defines main(input, context); Node.js default-exports a function (input, context). The return value must be JSON.
The code has no network and only the standard library, and nothing is kept between calls, so put all the data it needs in the source.
A failed run answers with its stderr: fix the code and call again.`;

export const parameters = z.object({
  runtime: z.enum(['python313', 'node24']),
  source: z.string().min(1).max(65_536).describe('One complete source file'),
});

const gregale = () => createClient(process.env.GREGALE_API_BASE ?? 'https://api.gregale.dev', { token: process.env.GREGALE_API_KEY });

// The limits are yours, not the model's: 10 s fits every paid plan. Memory stays
// at the default 128 MB, the size Gregale keeps ready to start fastest.
const limits = { timeout_ms: 10_000, max_output_bytes: 65_536 };

/** Runs the code, waits for it to finish and answers with text for the model. */
export async function runCode({ runtime, source }, { signal } = {}) {
  const run = await gregale().runExecution({ runtime, source, limits }, { signal });
  return JSON.stringify({
    status: run.status,
    result: run.result,
    stdout: run.stdout,
    stderr: run.stderr,
    failure: run.failure,
    output_truncated: run.output_truncated || undefined,
  });
}
