import type { WorkflowSandboxJobOptions } from './workflow-sandbox.js';

type WithoutCommand<T> = T extends unknown ? Omit<T, 'command' | 'deadlineMs'> : never;
export type SandboxToolOptions = WithoutCommand<WorkflowSandboxJobOptions> & {
  name?: string;
  description?: string;
  requiresApproval?: boolean;
  /** Trusted argv for each command the model may select. */
  commands: Readonly<Record<string, readonly string[]>>;
};

export interface SandboxTool {
  readonly kind: 'sandbox';
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
  requiresApproval?: boolean;
  resolve(input: unknown): WorkflowSandboxJobOptions | undefined;
}

export function commandMap(commands: SandboxToolOptions['commands']) {
  const allowed = new Map<string, readonly string[]>();
  for (const [alias, argv] of Object.entries(commands)) {
    if (!/^[A-Za-z0-9_-]{1,64}$/.test(alias) || !Array.isArray(argv) || !argv[0] ||
        !argv.every(arg => typeof arg === 'string')) throw new Error('invalid sandbox command name or argv');
    allowed.set(alias, [...argv]);
  }
  if (!allowed.size) throw new Error('sandbox needs at least one command');
  return allowed;
}

/** The only model-controlled data is a command name. The agent loop owns the durable job. */
export function sandboxTool(options: SandboxToolOptions): SandboxTool {
  const { name = 'sandbox', description = 'Run a named command in a sandbox and return its job receipt.',
    requiresApproval, commands, ...job } = options;
  if (!/^[A-Za-z0-9_-]{1,64}$/.test(name)) throw new Error('invalid sandbox tool name');
  const allowed = commandMap(commands);
  return {
    kind: 'sandbox', name, description, requiresApproval,
    inputSchema: {
      type: 'object', properties: { command: { type: 'string', enum: [...allowed.keys()] } },
      required: ['command'], additionalProperties: false,
    },
    resolve(input) {
      if (!input || typeof input !== 'object' || Array.isArray(input) ||
          !Object.hasOwn(input, 'command') || Object.keys(input).length !== 1) return;
      const alias = (input as { command: unknown }).command;
      const command = typeof alias === 'string' && allowed.get(alias);
      if (command) return { ...job, command };
    },
  };
}
