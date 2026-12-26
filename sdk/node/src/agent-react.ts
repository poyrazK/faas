'use client';
// A hosted Gregale agent in a React app (`@gregale/sdk-node/agent/react`).
//
//   <GregaleAgent src="https://support.gregale.app" label="Ask us" />
//
//   function Cart({ add }) {
//     useAgentTool('add_to_cart', {
//       description: "Add a product to the visitor's cart.",
//       input: { sku: "The product's SKU" },
//     }, ({ sku }) => add(sku));
//   }
//
// The chat itself is served by the agent (`gregale agent create`). React 18 or
// later is required.

import { useEffect, useRef } from 'react';

/** A field of a tool's input: what it is, or its JSON Schema. */
export type AgentToolField = string | Record<string, unknown>;

export interface AgentToolOptions {
  /** Tells the model what the tool does and when to use it. */
  description: string;
  /** What the visitor reads when asked to allow a call. Defaults to the name. */
  title?: string;
  /** The input's fields; every one is required. */
  input?: Record<string, AgentToolField>;
  /** The whole JSON Schema, in place of `input`. */
  input_schema?: Record<string, unknown>;
  /** The tool changes nothing, so it runs without asking the visitor. */
  readOnly?: boolean;
}

/** The page's side of the agent, `window.gregaleAgent` once its script has loaded. */
export interface PageAgent {
  tool(name: string, options: AgentToolOptions, run: (input: never) => unknown): () => void;
  user(token: string | null | (() => string | null | Promise<string | null>)): void;
  open(): void;
  close(): void;
  /** Missing in agents made before the React component. */
  show?(visible: boolean): void;
}

type Queue = { push(...fns: Array<(agent: PageAgent) => void>): unknown };

// withAgent runs fn now, or when the agent's script has loaded.
function withAgent(fn: (agent: PageAgent) => void): void {
  const page = window as unknown as { gregaleAgent?: Queue };
  (page.gregaleAgent ??= [] as Queue).push(fn);
}

export interface GregaleAgentProps {
  /** The agent's URL, as `gregale agent create` printed it. */
  src: string;
  /** The button's text. */
  label?: string;
  /** The button's color. */
  color?: string;
  /** Who is signed in, by your own ID. Leave it out for an anonymous visitor. */
  userId?: string | null;
  /** Returns a token for that user from your backend. */
  userToken?: () => string | null | Promise<string | null>;
}

/**
 * Shows the agent's button while it is mounted. A page has one agent: `src`,
 * `label` and `color` are read when it is first mounted.
 */
export function GregaleAgent({ src, label, color, userId, userToken }: GregaleAgentProps): null {
  useEffect(() => {
    const url = `${src.replace(/\/+$/, '')}/agent.js`;
    if (!document.querySelector('script[data-gregale-agent]')) {
      const script = document.createElement('script');
      script.src = url;
      script.async = true;
      script.dataset.gregaleAgent = '';
      if (label) script.dataset.label = label;
      if (color) script.dataset.color = color;
      document.head.append(script);
    }
    withAgent((agent) => agent.show?.(true));
    return () => withAgent((agent) => agent.show?.(false));
    // The script reads its settings once, so later changes have no effect.
  }, []);

  const token = useRef(userToken);
  token.current = userToken;
  const signedIn = userId != null && userToken != null;
  useEffect(() => {
    withAgent((agent) => agent.user(signedIn ? async () => (await token.current?.()) ?? null : null));
  }, [userId, signedIn]);
  return null;
}

/**
 * Lets the agent call `run` while the component is mounted. The visitor allows
 * each call first, unless the tool is `readOnly`. Check the input as you would
 * a form's: a model wrote it.
 */
export function useAgentTool<Input = Record<string, string>>(name: string, options: AgentToolOptions, run: (input: Input) => unknown): void {
  const latest = useRef(run);
  latest.current = run;
  const described = JSON.stringify(options);
  useEffect(() => {
    let remove: (() => void) | undefined;
    let gone = false;
    withAgent((agent) => {
      if (!gone) remove = agent.tool(name, JSON.parse(described) as AgentToolOptions, (input: Input) => latest.current(input));
    });
    return () => {
      gone = true;
      remove?.();
    };
  }, [name, described]);
}

/** Opens the chat, for a button of your own. */
export const openAgent = (): void => withAgent((agent) => agent.open());

/** Closes the chat. */
export const closeAgent = (): void => withAgent((agent) => agent.close());
