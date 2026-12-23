// Limits for anonymous visitors. The counters are in this instance's memory:
// they slow one visitor down, and they start over when the app parks or runs
// as several instances. The hard limits are the AI gateway's caps (README.md).
export const limits = {
  messageChars: 4_000,
  bodyBytes: 512 * 1024,
  turns: 40,
  historyChars: 100_000,
  modelCallsPerMessage: 6,
  outputTokensPerCall: 16_000,
  messagesPerMinute: 10,
  concurrentPerVisitor: 2,
};

export class VisitorLimiter {
  constructor({ perMinute = limits.messagesPerMinute, concurrent = limits.concurrentPerVisitor, now = Date.now } = {}) {
    Object.assign(this, { perMinute, concurrent, now });
    this.visitors = new Map();
  }

  // enter admits one message and returns the function that ends it, or null.
  enter(id) {
    const now = this.now();
    for (const [key, v] of this.visitors) {
      if (v.active === 0 && now - v.since >= 60_000) this.visitors.delete(key);
    }
    const visitor = this.visitors.get(id) ?? { since: now, count: 0, active: 0 };
    if (now - visitor.since >= 60_000) Object.assign(visitor, { since: now, count: 0 });
    if (visitor.count >= this.perMinute || visitor.active >= this.concurrent) return null;
    visitor.count++;
    visitor.active++;
    this.visitors.set(id, visitor);
    let left = false;
    return () => {
      if (!left) visitor.active--;
      left = true;
    };
  }
}
