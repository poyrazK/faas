import test from 'node:test';
import assert from 'node:assert/strict';
import { createElement, StrictMode } from 'react';
import TestRenderer, { act, type ReactTestRenderer } from 'react-test-renderer';
import { GregaleAgent, openAgent, useAgentTool, type PageAgent } from '../src/agent-react.js';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Queued = (agent: PageAgent) => void;

// page fakes the few browser parts the component uses. load is the agent's
// script arriving: it runs what was queued and everything pushed later.
function page() {
  const scripts: Array<{ src: string; dataset: Record<string, string> }> = [];
  const log: string[] = [];
  const tools = new Map<string, (input: never) => unknown>();
  let user: unknown = null;
  const agent: PageAgent = {
    tool(name, _options, run) { tools.set(name, run); return () => { if (tools.get(name) === run) tools.delete(name); }; },
    user(source) { user = source; },
    open: () => { log.push('open'); },
    close: () => { log.push('close'); },
    show: (visible) => { log.push(visible ? 'show' : 'hide'); },
  };
  const window = {} as { gregaleAgent?: { push(...fns: Queued[]): unknown } };
  Object.assign(globalThis, {
    window,
    document: {
      querySelector: () => scripts[0] ?? null,
      createElement: () => ({ src: '', dataset: {} }),
      head: { append: (script: (typeof scripts)[number]) => { scripts.push(script); } },
    },
  });
  return {
    scripts, log, tools,
    user: () => user,
    load() {
      const queued = window.gregaleAgent as unknown as Queued[];
      window.gregaleAgent = { push: (...fns) => fns.forEach((fn) => fn(agent)) };
      queued.forEach((fn) => fn(agent));
    },
  };
}

const render = async (element: Parameters<typeof TestRenderer.create>[0]): Promise<ReactTestRenderer> => {
  let renderer!: ReactTestRenderer;
  await act(async () => { renderer = TestRenderer.create(element); });
  return renderer;
};

test('the agent loads once and is hidden while it is not mounted', async () => {
  const p = page();
  const agent = createElement(StrictMode, null, createElement(GregaleAgent, { src: 'https://a.example/', label: 'Ask us', color: '#220055' }));
  const renderer = await render(agent);
  p.load();
  assert.deepEqual(p.scripts.map(({ src, dataset }) => [src, dataset.label, dataset.color]), [['https://a.example/agent.js', 'Ask us', '#220055']]);
  assert.equal(p.log.at(-1), 'show');
  await act(async () => { renderer.unmount(); });
  assert.equal(p.log.at(-1), 'hide');
  await render(agent);
  assert.equal(p.scripts.length, 1);
  assert.equal(p.log.at(-1), 'show');
  openAgent();
  assert.equal(p.log.at(-1), 'open');
});

test('a tool runs the latest function and goes away with its component', async () => {
  const p = page();
  function Cart({ items, name = 'add' }: { items: string[]; name?: string }) {
    useAgentTool<{ sku: string }>(name, { description: 'Add', input: { sku: 'SKU' } }, ({ sku }) => [...items, sku]);
    return null;
  }
  const gone = await render(createElement(Cart, { items: [], name: 'gone' }));
  const renderer = await render(createElement(Cart, { items: [] }));
  await act(async () => { gone.unmount(); });
  p.load();
  assert.deepEqual([...p.tools.keys()], ['add']);
  await act(async () => { renderer.update(createElement(Cart, { items: ['a'] })); });
  assert.deepEqual(p.tools.get('add')!({ sku: 'b' } as never), ['a', 'b']);
  await act(async () => { renderer.unmount(); });
  assert.equal(p.tools.size, 0);
});

test('the user changes only when the ID does', async () => {
  const p = page();
  const signedIn = (userId: string | null, token: string) => createElement(GregaleAgent, { src: 'https://a.example', userId, userToken: () => token });
  const renderer = await render(signedIn('1', 'first'));
  p.load();
  const source = p.user() as () => Promise<string>;
  await act(async () => { renderer.update(signedIn('1', 'second')); });
  assert.equal(p.user(), source);
  assert.equal(await source(), 'second');
  await act(async () => { renderer.update(signedIn('2', 'third')); });
  assert.notEqual(p.user(), source);
  await act(async () => { renderer.update(signedIn(null, 'third')); });
  assert.equal(p.user(), null);
});
