// Limits for anonymous visitors. The counters are in this instance's memory:
// they slow one visitor down, and they start over when the app parks or runs
// as several instances. The hard limits are the AI gateway's caps (README.md).
// To change one, name it under "limits" in agent.json, not here.
export const limits = {
  messageChars: 4_000,
  bodyBytes: 512 * 1024,
  turns: 40,
  historyChars: 100_000,
  modelCallsPerMessage: 6,
  outputTokensPerCall: 16_000,
  messagesPerMinute: 10,
  pageStepsPerMinute: 40, // answers continued after a tool ran in the page
  pageTools: 20,
  pageToolChars: 20_000,
  pageResultChars: 20_000,
  concurrentPerVisitor: 2,
  handoffsPerHour: 20, // chats handed to your team, from all visitors together
  handoffsPerVisitor: 3, // of these, from one visitor
  mcpCallsPerMinute: 120, // from one address; an AI app may serve many people from one
  mcpConcurrent: 10,
};

// setLimits applies the limits agent.json names.
export function setLimits(changes = {}) {
  for (const [name, value] of Object.entries(changes)) {
    if (!Object.hasOwn(limits, name)) throw new Error(`agent.json: limits has ${name}; use one of ${Object.keys(limits).join(", ")}`);
    if (!Number.isSafeInteger(value) || value < 1) throw new Error(`agent.json: limits.${name} must be a whole number above 0`);
  }
  Object.assign(limits, changes);
}

export class VisitorLimiter {
  constructor({ perMinute = limits.messagesPerMinute, stepsPerMinute = limits.pageStepsPerMinute, concurrent = limits.concurrentPerVisitor, now = Date.now } = {}) {
    Object.assign(this, { perMinute, stepsPerMinute, concurrent, now });
    this.visitors = new Map();
  }

  // enter admits one message, or one step that continues a message, and returns
  // the function that ends it, or null.
  enter(id, step = false) {
    const now = this.now();
    for (const [key, v] of this.visitors) {
      if (v.active === 0 && now - v.since >= 60_000) this.visitors.delete(key);
    }
    const visitor = this.visitors.get(id) ?? { since: now, count: 0, steps: 0, active: 0 };
    if (now - visitor.since >= 60_000) Object.assign(visitor, { since: now, count: 0, steps: 0 });
    const full = step ? visitor.steps >= this.stepsPerMinute : visitor.count >= this.perMinute;
    if (full || visitor.active >= this.concurrent) return null;
    if (step) visitor.steps++;
    else visitor.count++;
    visitor.active++;
    this.visitors.set(id, visitor);
    let left = false;
    return () => {
      if (!left) visitor.active--;
      left = true;
    };
  }
}
