import { createHash, createHmac } from 'node:crypto';
import { AGENT_CONTEXT_HEADER, AGENT_CONTEXT_RUN_HEADER, isValidAgentContext, isValidContextRun } from './agent-context.js';
import { AI_CUSTOMER_HEADER, currentGregaleCustomer } from './release-context.js';

export { AI_CUSTOMER_HEADER };

/** Header naming the end user of an AI gateway call; it attributes and limits the call (ADR-994). */
export const AI_USER_HEADER = 'X-Gregale-AI-User';

/** Header naming the conversation of an AI gateway call; pooled provider keys stick to it (ADR-994). */
export const AI_SESSION_HEADER = 'X-Gregale-AI-Session';

/** Header naming up to five `key=value` tags of an AI gateway call (ADR-1436). */
export const AI_TAGS_HEADER = 'X-Gregale-AI-Tags';

/** Header naming the agent task, or trace, an AI gateway call belongs to (ADR 20261020202035). */
export const AI_TRACE_HEADER = 'X-Gregale-AI-Trace';

/** Response header carrying a call's ID, which feedback names (ADR 20261021171712). */
export const AI_CALL_HEADER = 'X-Gregale-AI-Call';

const AI_ID_PATTERN = /^[A-Za-z0-9._:@+=/|-]{1,64}$/;
const AI_TAG_KEY_PATTERN = /^[a-z][a-z0-9_.-]{0,31}$/;
const AI_TAG_VALUE_PATTERN = /^[A-Za-z0-9._:@+/-]{1,64}$/;
const AI_FEEDBACK_LABEL_PATTERN = /^[a-z][a-z0-9_.-]{0,31}$/;
const AI_TAGS_MAX = 5;

/** A helper argument the gateway would reject. Messages never include header values. */
export class AIGatewayError extends Error {
  constructor(message: string) {
    super(`ai-gateway: ${message}`);
    this.name = 'AIGatewayError';
  }
}

const AI_CUSTOMER_UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Whether a value is accepted as an X-Gregale-AI-Customer: a customer (platform tenant) UUID or `ref:EXTERNAL_REF`. */
export function isValidAICustomer(value: string): boolean {
  if (value.startsWith('ref:')) {
    const bytes = new TextEncoder().encode(value.slice(4)).length;
    return bytes >= 1 && bytes <= 256 && !/[\r\n]/.test(value);
  }
  return AI_CUSTOMER_UUID_PATTERN.test(value) && value !== '00000000-0000-0000-0000-000000000000';
}

/** Whether a value is accepted as an X-Gregale-AI-User or X-Gregale-AI-Session ID. */
export function isValidAIUserId(value: string): boolean {
  return AI_ID_PATTERN.test(value);
}

/** One integration (`/i/{id}`) or one AI route (`/r/{id}`). */
export type AIGatewayTarget = { integration: string; route?: never } | { route: string; integration?: never };

export interface AIGatewayURLOptions {
  /** Environment to read GREGALE_OUTBOUND_URL from; defaults to process.env. */
  env?: Record<string, string | undefined>;
}

/**
 * Base URL of an integration or route on the app's outbound relay. Append
 * the provider path, e.g. `${aiGatewayURL({ route })}/v1` as an OpenAI
 * client's baseURL. Throws when the app has no GREGALE_OUTBOUND_URL.
 */
export function aiGatewayURL(target: AIGatewayTarget, options: AIGatewayURLOptions = {}): string {
  const env = options.env ?? process.env;
  const base = env.GREGALE_OUTBOUND_URL;
  if (!base) throw new AIGatewayError('GREGALE_OUTBOUND_URL is not set; the outbound relay is only available inside Gregale apps');
  const id = target.integration ?? target.route;
  if (!id || id.includes('/')) throw new AIGatewayError('target needs one integration or route ID');
  return `${base.replace(/\/+$/, '')}/${target.integration ? 'i' : 'r'}/${encodeURIComponent(id)}`;
}

/** The end user, conversation, tags, trace and context of one AI call. */
export interface AIGatewayCaller {
  user?: string;
  session?: string;
  /** Up to five tags, such as `{ feature: 'search' }`, to see and cap cost by. */
  tags?: Record<string, string>;
  /** The agent task the call belongs to; calls of one trace are seen and limited together. */
  trace?: string;
  /**
   * The customer (platform tenant) the call serves: its UUID or
   * `ref:EXTERNAL_REF`. Defaults to the verified customer of the request
   * being handled.
   */
  customer?: string;
  /** The context package whose pinned files the gateway adds: `<name>@live` or `<name>@<version>`. */
  context?: string;
  /** The context run the call belongs to, such as a task ID. */
  contextRun?: string;
}

/** Headers naming a call's end user, conversation, tags and trace. Throws on a value the gateway would reject. */
export function aiGatewayHeaders(caller: AIGatewayCaller): Record<string, string> {
  const headers: Record<string, string> = {};
  for (const [name, value] of [[AI_USER_HEADER, caller.user], [AI_SESSION_HEADER, caller.session]] as const) {
    if (value === undefined) continue;
    if (!isValidAIUserId(value)) {
      throw new AIGatewayError(`${name} must be 1 to 64 letters, digits or . _ : @ + = / | -; use opaqueAIUserId for raw identifiers`);
    }
    headers[name] = value;
  }
  if (caller.customer !== undefined) {
    if (!isValidAICustomer(caller.customer)) throw new AIGatewayError(`${AI_CUSTOMER_HEADER} must be a customer UUID or ref:EXTERNAL_REF of 1 to 256 bytes`);
    headers[AI_CUSTOMER_HEADER] = caller.customer;
  }
  if (caller.trace !== undefined) {
    if (!AI_ID_PATTERN.test(caller.trace)) throw new AIGatewayError(`${AI_TRACE_HEADER} must be 1 to 64 letters, digits or . _ : @ + = / | -`);
    headers[AI_TRACE_HEADER] = caller.trace;
  }
  if (caller.context !== undefined) {
    if (!isValidAgentContext(caller.context)) throw new AIGatewayError(`${AGENT_CONTEXT_HEADER} must be <name>, <name>@live or <name>@<version>`);
    headers[AGENT_CONTEXT_HEADER] = caller.context;
  }
  if (caller.contextRun !== undefined) {
    if (!isValidContextRun(caller.contextRun)) throw new AIGatewayError(`${AGENT_CONTEXT_RUN_HEADER} must be 1 to 128 letters, digits or . _ : @ + = | -`);
    headers[AGENT_CONTEXT_RUN_HEADER] = caller.contextRun;
  }
  if (caller.tags !== undefined) {
    const entries = Object.entries(caller.tags);
    if (entries.length === 0 || entries.length > AI_TAGS_MAX) throw new AIGatewayError(`${AI_TAGS_HEADER} takes 1 to ${AI_TAGS_MAX} tags`);
    for (const [key, value] of entries) {
      if (!AI_TAG_KEY_PATTERN.test(key) || !AI_TAG_VALUE_PATTERN.test(value)) {
        throw new AIGatewayError(
          `${AI_TAGS_HEADER} keys are 1 to 32 lowercase letters, digits, _ . or - starting with a letter; values 1 to 64 letters, digits or . _ : @ + / -`,
        );
      }
    }
    headers[AI_TAGS_HEADER] = entries.map(([key, value]) => `${key}=${value}`).join(',');
  }
  return headers;
}

/**
 * A stable, opaque end-user ID for a raw identifier such as an e-mail
 * address, so personal data never reaches the gateway's usage rows. With a
 * secret the ID is an HMAC and cannot be guessed back from the raw value.
 */
export function opaqueAIUserId(raw: string, secret?: string): string {
  const digest = secret === undefined ? createHash('sha256').update(raw) : createHmac('sha256', secret).update(raw);
  return `u_${digest.digest('base64url')}`;
}

/**
 * Wrap fetch so every call carries the caller's AI gateway headers, e.g. as an
 * OpenAI client's `fetch`. A call made while handling a verified customer's
 * request names that customer unless the caller or the call names one.
 */
export function withAIGatewayHeaders(fetchImpl: typeof fetch, caller: AIGatewayCaller = {}): typeof fetch {
  const fixed = aiGatewayHeaders(caller);
  return (input, init) => {
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    for (const [name, value] of Object.entries(fixed)) headers.set(name, value);
    const customer = currentGregaleCustomer();
    if (customer && !headers.has(AI_CUSTOMER_HEADER)) headers.set(AI_CUSTOMER_HEADER, customer);
    return fetchImpl(input, { ...init, headers });
  };
}

/** One rating of an AI gateway call. */
export interface AIGatewayFeedback {
  /** The integration the call went through. */
  integration: string;
  /** The call's ID, from its `X-Gregale-AI-Call` response header. */
  callId: string;
  rating: 'good' | 'bad';
  /** An optional short key, such as `wrong_answer`. */
  label?: string;
  /** Environment to read GREGALE_OUTBOUND_URL from; defaults to process.env. */
  env?: Record<string, string | undefined>;
  fetch?: typeof fetch;
}

/**
 * Rate one of the app's AI gateway calls (ADR 20261021171712). The
 * integration needs its request log on. A later rating of the same call
 * replaces the earlier one.
 */
export async function aiGatewayFeedback(feedback: AIGatewayFeedback): Promise<void> {
  if (feedback.rating !== 'good' && feedback.rating !== 'bad') throw new AIGatewayError('rating must be good or bad');
  if (feedback.label !== undefined && !AI_FEEDBACK_LABEL_PATTERN.test(feedback.label)) {
    throw new AIGatewayError('label must be 1 to 32 lowercase letters, digits, _ . or - starting with a letter');
  }
  if (!feedback.callId) throw new AIGatewayError('callId is the X-Gregale-AI-Call response header');
  const url = `${aiGatewayURL({ integration: feedback.integration }, { env: feedback.env })}/_gregale/feedback`;
  const body: Record<string, string> = { call_id: feedback.callId, rating: feedback.rating };
  if (feedback.label !== undefined) body.label = feedback.label;
  const response = await (feedback.fetch ?? fetch)(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!response.ok) throw new AIGatewayError(`feedback was refused with status ${response.status}`);
}

/** Response header naming the managed prompt version that served a call (ADR 20261114180740). */
export const AI_PROMPT_VERSION_HEADER = 'X-Gregale-AI-Prompt-Version';

const AI_PROMPT_NAME_PATTERN = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

/** Options of one managed prompt call. */
export interface AIPromptRunOptions {
  /** OpenAI chat messages appended after the template's, such as the conversation so far. */
  messages?: unknown[];
  /** Pin a version instead of the live one (or the canary's share of calls). */
  version?: number;
  /** The end user, conversation, tags and trace of the call. */
  caller?: AIGatewayCaller;
  /** Environment to read GREGALE_OUTBOUND_URL from; defaults to process.env. */
  env?: Record<string, string | undefined>;
  fetch?: typeof fetch;
}

/** The answer of a managed prompt call. */
export interface AIPromptResult {
  /** The OpenAI chat completions response. */
  completion: unknown;
  /** The first choice's message text, or '' when it has none. */
  text: string;
  /** The version that served the call. */
  version: number;
  /** The call's ID, which aiGatewayFeedback names. */
  callId: string | null;
}

/** A managed prompt the app calls by name at `$GREGALE_OUTBOUND_URL/p/{name}` (ADR 20261114180740). */
export interface AIPrompt {
  /** Render the prompt with these variables and return the model's answer. */
  run(variables?: Record<string, string>, options?: AIPromptRunOptions): Promise<AIPromptResult>;
  /** The same call with `stream: true`; the response body is OpenAI chat completions SSE. */
  stream(variables?: Record<string, string>, options?: AIPromptRunOptions): Promise<Response>;
}

async function callAIPrompt(
  name: string,
  variables: Record<string, string> | undefined,
  options: AIPromptRunOptions,
  stream: boolean,
): Promise<Response> {
  const base = (options.env ?? process.env).GREGALE_OUTBOUND_URL;
  if (!base) throw new AIGatewayError('GREGALE_OUTBOUND_URL is not set; the outbound relay is only available inside Gregale apps');
  if (options.version !== undefined && (!Number.isInteger(options.version) || options.version < 1)) {
    throw new AIGatewayError('version must be a positive integer');
  }
  const body: Record<string, unknown> = {};
  if (variables !== undefined && Object.keys(variables).length > 0) body.variables = variables;
  if (options.messages !== undefined && options.messages.length > 0) body.messages = options.messages;
  if (options.version !== undefined) body.version = options.version;
  if (stream) body.stream = true;
  const headers = { 'Content-Type': 'application/json', ...aiGatewayHeaders(options.caller ?? {}) };
  const response = await (options.fetch ?? fetch)(`${base.replace(/\/+$/, '')}/p/${name}`, {
    method: 'POST',
    headers,
    body: JSON.stringify(body),
  });
  if (response.ok) return response;
  let code = '';
  try {
    const problem = (await response.json()) as { code?: unknown };
    if (typeof problem.code === 'string') code = ` (${problem.code})`;
  } catch {
    // Not a problem document.
  }
  throw new AIGatewayError(`prompt call was refused with status ${response.status}${code}`);
}

/** A managed prompt by name, such as `aiPrompt('support-reply').run({ question })`. */
export function aiPrompt(name: string): AIPrompt {
  if (!AI_PROMPT_NAME_PATTERN.test(name)) throw new AIGatewayError('a prompt name is a DNS label: lowercase letters, digits and -');
  return {
    async run(variables, options = {}) {
      const response = await callAIPrompt(name, variables, options, false);
      const completion = (await response.json()) as { choices?: { message?: { content?: unknown } }[] };
      const content = completion?.choices?.[0]?.message?.content;
      return {
        completion,
        text: typeof content === 'string' ? content : '',
        version: Number(response.headers.get(AI_PROMPT_VERSION_HEADER) ?? 0),
        callId: response.headers.get(AI_CALL_HEADER),
      };
    },
    stream(variables, options = {}) {
      return callAIPrompt(name, variables, options, true);
    },
  };
}
