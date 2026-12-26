'use strict';
// Gregale automatic issue capture for Node (ADR-20261223211542).
//
// guest-init injects this file with NODE_OPTIONS=--require when the app has
// automatic issue capture on. It notes the errors Express, Fastify, Hono and
// Next.js hand to their own error paths, and writes one event to the spool
// directory when that request ends in a 5xx, or when the process dies from an
// uncaught error. guest-init reads the spool and delivers the events: this
// file opens no socket, starts no timer and holds no credential.
//
// It must never write to stdout (function adapters frame responses there),
// never keep the event loop alive, and never change what the app does. Every
// entry point into this file therefore swallows its own failures.
//
// Nothing here may put a real URL, query string, header, body or parameter
// value into an event. Routes are patterns; breadcrumbs are host and status.
(function gregaleIssueCapture() {
  if (process.env.GREGALE_ISSUE_CAPTURE !== '1') return;
  const spool = process.env.GREGALE_ISSUE_SPOOL;
  if (!spool || isPackageManagerLauncher(process.argv[1])) return;
  const marker = Symbol.for('gregale.issueCapture');
  if (globalThis[marker]) return;

  let fs, path, http, crypto, util, Module, AsyncLocalStorage, channels;
  try {
    fs = require('fs');
    path = require('path');
    http = require('http');
    crypto = require('crypto');
    util = require('util');
    Module = require('module');
    AsyncLocalStorage = require('async_hooks').AsyncLocalStorage;
  } catch (_) {
    return;
  }
  if (!AsyncLocalStorage) return;
  try {
    channels = require('diagnostics_channel');
  } catch (_) {
    channels = null; // Node 14: errors without breadcrumbs
  }

  const MAX_EVENT_BYTES = 65536;
  const EVIDENCE_BYTES = 61440;
  const MAX_FRAMES = 32;
  const MAX_CAUSES = 8;
  const MAX_CRUMBS = 16;
  // One process may write a burst of 30 events and then one every two
  // seconds. The plan's per-app limit is enforced by the control plane.
  const BURST = 30;
  const REFILL_MS = 2000;

  const { openSync, writeSync, closeSync, renameSync, unlinkSync } = fs;
  const requests = new AsyncLocalStorage();
  const claimed = new WeakSet(); // errors the app reports itself through the SDK
  let tokens = BURST;
  let refilledAt = Date.now();
  let sequence = 0;

  function quietly(fn) {
    return function guarded() {
      try {
        return fn.apply(this, arguments);
      } catch (_) {
        return undefined;
      }
    };
  }

  function bounded(value, limit) {
    const bytes = Buffer.from(String(value), 'utf8');
    let cut = Math.min(bytes.length, limit);
    while (cut < bytes.length && (bytes[cut] & 0xc0) === 0x80) cut--;
    return bytes.toString('utf8', 0, cut);
  }

  function isError(value) {
    return value instanceof Error || util.types.isNativeError(value);
  }

  // Matches the Node SDK's frame parser, so an automatic event and an SDK
  // event for one failure get the same fingerprint.
  function framesFor(error) {
    const frames = [];
    const stack = typeof error.stack === 'string' ? error.stack : '';
    for (const line of stack.split('\n').slice(1)) {
      const match = line.match(/^\s*at\s+(?:(.*?)\s+\(|async\s+)?(.+?):(\d+):(\d+)\)?$/);
      if (match && match[2] !== __filename) {
        frames.push({
          file: bounded(match[2], 512),
          function: bounded(match[1] || '<anonymous>', 512),
          line: Number(match[3]),
          in_app: !match[2].startsWith('node:') && !match[2].includes('/node_modules/'),
        });
      }
      if (frames.length === MAX_FRAMES) break;
    }
    return frames;
  }

  function causesFor(error, event) {
    const seen = new Set([error]);
    let current = error;
    event.causes = [];
    try {
      for (;;) {
        if (Array.isArray(current.errors) && current.errors.length && current.name === 'AggregateError') {
          event.causes_incomplete = true;
          return;
        }
        const cause = current.cause;
        if (cause === undefined) return;
        if (!isError(cause) || seen.has(cause) || event.causes.length === MAX_CAUSES) {
          event.causes_incomplete = true;
          return;
        }
        seen.add(cause);
        event.causes.push({
          exception_type: bounded(cause.name || 'Error', 256),
          message: bounded(cause.message, 2048),
          error_code: typeof cause.code === 'string' ? bounded(cause.code, 256) : undefined,
          frames: framesFor(cause),
          frame_order: 'newest-first',
        });
        current = cause;
      }
    } catch (_) {
      event.causes_incomplete = true;
    }
  }

  function buildEvent(value, context) {
    const native = isError(value);
    const event = {
      event_id: crypto.randomUUID ? crypto.randomUUID() : randomUUID(),
      occurred_at: new Date().toISOString(),
      exception_type: bounded(native && typeof value.name === 'string' && value.name.trim() ? value.name : 'Error', 256),
      // A thrown object may hold customer data, so only its type is reported.
      message: native ? bounded(value.message, 2048)
        : bounded(value !== null && typeof value === 'object' ? 'Non-error object thrown' : String(value), 2048),
      stack_trace: native && typeof value.stack === 'string' ? bounded(value.stack, 16384) : undefined,
      frames: native ? framesFor(value) : [],
      frame_order: 'newest-first',
      grouping_strategy: 'cause-chain-v1',
      source_kind: 'exception',
    };
    if (native) causesFor(value, event);
    else event.causes = [];
    const size = () => Buffer.byteLength(JSON.stringify(event), 'utf8');
    while (event.causes.length && size() > EVIDENCE_BYTES) {
      event.causes.pop();
      event.causes_incomplete = true;
    }
    if (size() > EVIDENCE_BYTES) event.stack_trace = undefined;
    while (event.frames.length > 1 && size() > EVIDENCE_BYTES) event.frames.pop();
    if (context) {
      if (context.requestID) event.request_id = bounded(context.requestID, 256);
      if (context.traceID) event.trace_id = context.traceID;
      if (context.route) event.route = bounded(context.route, 256);
      if (context.status >= 400 && context.status <= 599) event.http_status = context.status;
      if (context.crumbs.length) event.breadcrumbs = context.crumbs.slice();
      if (context.crumbsDropped) event.breadcrumbs_dropped = context.crumbsDropped;
    }
    while (event.breadcrumbs && event.breadcrumbs.length && size() > MAX_EVENT_BYTES) {
      event.breadcrumbs.shift();
      event.breadcrumbs_dropped = (event.breadcrumbs_dropped || 0) + 1;
    }
    return event;
  }

  function randomUUID() {
    const b = crypto.randomBytes(16);
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    const h = b.toString('hex');
    return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
  }

  function takeToken() {
    const now = Date.now();
    const earned = Math.floor((now - refilledAt) / REFILL_MS);
    if (earned > 0 || now < refilledAt) {
      tokens = Math.min(BURST, tokens + Math.max(0, earned));
      refilledAt = now;
    }
    if (tokens <= 0) return false;
    tokens--;
    return true;
  }

  // The write is synchronous so an event survives the process dying right
  // after it. The spool is a small tmpfs that guest-init empties. Returns the
  // ID of the event that holds this error, if one was stored.
  function write(value, context) {
    if (value !== null && typeof value === 'object' && claimed.has(value)) return undefined;
    if (context) {
      // Next.js may name one error again after the response has finished.
      if (context.reported && context.reported.error === value) return context.reported.id;
      context.reported = { error: value };
    }
    if (!takeToken()) return undefined;
    const event = buildEvent(value, context);
    const body = JSON.stringify(event);
    if (Buffer.byteLength(body, 'utf8') > MAX_EVENT_BYTES) return undefined;
    const name = path.join(spool, `${process.pid}-${++sequence}-${crypto.randomBytes(6).toString('hex')}`);
    const fd = openSync(`${name}.tmp`, 'wx', 0o600);
    try {
      writeSync(fd, body);
    } catch (error) {
      closeSync(fd);
      unlinkSync(`${name}.tmp`);
      throw error;
    }
    closeSync(fd);
    renameSync(`${name}.tmp`, `${name}.json`);
    if (context) context.reported.id = event.event_id;
    return event.event_id;
  }

  function header(req, name) {
    const value = req.headers && req.headers[name];
    return typeof value === 'string' ? value : '';
  }

  function traceID(req) {
    const parent = /^[0-9a-f]{2}-([0-9a-f]{32})-/.exec(header(req, 'traceparent'));
    const id = parent ? parent[1] : header(req, 'x-gregale-trace-id').toLowerCase();
    return /^[0-9a-f]{32}$/.test(id) && /[1-9a-f]/.test(id) ? id : undefined;
  }

  function begin(req, res) {
    const context = {
      requestID: header(req, 'x-faas-request-id'),
      traceID: traceID(req),
      status: 0,
      route: '',
      req,
      mounts: new Map(),
      parents: new Map(),
      crumbs: [],
      crumbsDropped: 0,
      noted: null,
      reported: null,
      done: false,
    };
    const end = quietly(() => {
      if (context.done) return;
      context.done = true;
      context.status = res.headersSent ? res.statusCode : 0;
      settle(context);
    });
    res.once('finish', end);
    res.once('close', end);
    return context;
  }

  function settle(context) {
    const noted = context.noted;
    if (!noted || !(context.status >= 500 || noted.always)) return;
    context.noted = null;
    write(noted.error, context);
  }

  // note remembers the error a framework is about to turn into a response.
  // The last one wins: it is the one behind the final status. options.always
  // marks an error the framework already declared unhandled, which is
  // reported even when streaming had started with a 200.
  const note = quietly((error, options) => {
    const context = requests.getStore();
    if (!context || error === undefined || error === null) return;
    const again = context.noted !== null && context.noted.error === error;
    // An error passes through outer routers on its way out; the innermost
    // route, seen first, is the one that failed.
    if (!again || !context.route) context.route = (options && options.route) || '';
    context.noted = { error, always: Boolean(options && options.always) || (again && context.noted.always) };
    if (context.done) settle(context);
  });

  // The Gregale SDK calls claim for an error it reports itself, so the app's
  // own report, which may carry tags and a chosen fingerprint, is the only one.
  const claim = quietly((error) => { claimed.add(error); });
  // A crash is worth two routes: the SDK sends its own report under the ID of
  // the event stored here, and the control plane keeps whichever comes first.
  let fatal;
  const fatalEventID = (error) => (fatal && Object.is(fatal.error, error) ? fatal.id : undefined);
  Object.defineProperty(globalThis, marker, { value: Object.freeze({ claim, fatalEventID }), enumerable: false });

  // One context per incoming request.
  const emit = http.Server.prototype.emit;
  http.Server.prototype.emit = function emitWithIssueContext(event, req, res) {
    if (event !== 'request' || !req || !res) return emit.apply(this, arguments);
    let context;
    try {
      context = begin(req, res);
    } catch (_) {
      return emit.apply(this, arguments);
    }
    return requests.run(context, () => emit.apply(this, arguments));
  };

  // Observes only: Node prints the error and exits as it always does.
  process.on('uncaughtExceptionMonitor', quietly((error) => {
    const context = requests.getStore();
    if (context && !context.done) {
      context.done = true;
      context.status = 500;
    }
    fatal = undefined;
    fatal = { error, id: write(error, context) };
  }));

  // --- Breadcrumbs: the hosts this request called, and what they answered.

  function crumb(context, host, status) {
    if (!context || !host) return;
    if (context.crumbs.length === MAX_CRUMBS) {
      context.crumbs.shift();
      context.crumbsDropped++;
    }
    context.crumbs.push({
      occurred_at: new Date().toISOString(),
      category: 'http',
      level: !status || status >= 500 ? 'error' : status >= 400 ? 'warning' : 'info',
      message: bounded(`${host} ${status || 'failed'}`, 256),
    });
  }

  if (channels) {
    const callers = new WeakMap();
    const subscribe = (name, fn) => {
      try {
        channels.channel(name).subscribe(quietly(fn));
      } catch (_) { /* a Node version without this channel */ }
    };
    const start = (message) => {
      const context = requests.getStore();
      if (context && message.request) callers.set(message.request, context);
    };
    const finish = (message, host, status) => {
      const context = callers.get(message.request);
      callers.delete(message.request);
      crumb(context, host, status);
    };
    const origin = (request) => {
      try {
        return new URL(String(request.origin)).host;
      } catch (_) {
        return '';
      }
    };
    subscribe('undici:request:create', start);
    subscribe('undici:request:headers', (m) => finish(m, origin(m.request), m.response.statusCode));
    subscribe('undici:request:error', (m) => finish(m, origin(m.request), 0));
    const clientHost = (request) => String((request.getHeader && request.getHeader('host')) || request.host || '');
    subscribe('http.client.request.start', start);
    subscribe('http.client.response.finish', (m) => finish(m, clientHost(m.request), m.response.statusCode));
    subscribe('http.client.request.error', (m) => finish(m, clientHost(m.request), 0));
  }

  // --- Frameworks.

  function patternOf(value) {
    const first = Array.isArray(value) ? value[0] : value;
    return typeof first === 'string' ? first : first instanceof RegExp ? String(first) : '';
  }

  // Express puts the matched text, not the pattern, in req.baseUrl. A router
  // mounted at /users/:id must be reported that way, never as /users/42, so
  // each layer's pattern is kept when the app registers it, and joined to the
  // pattern of the router that matched it. Matched text is never used.
  const layerPatterns = new WeakMap();

  function noteMatch(layer) {
    const context = requests.getStore();
    // Express resets baseUrl to the enclosing router's before it matches.
    if (context) context.parents.set(layer, context.req.baseUrl || '');
  }

  function rememberMount(layer, req) {
    const context = requests.getStore();
    if (!context || !req.baseUrl) return;
    const parent = context.parents.get(layer);
    if (parent === req.baseUrl) return; // mounted at "/": adds nothing
    if (parent === undefined) { // a handler inside a route: not a mount
      if (!context.mounts.has(req.baseUrl)) context.mounts.set(req.baseUrl, '/*');
      return;
    }
    const outer = parent === '' ? '' : context.mounts.get(parent);
    const own = patternOf(layerPatterns.get(layer));
    context.mounts.set(req.baseUrl, outer !== undefined && own ? outer + (own.startsWith('/') ? own : `/${own}`) : '/*');
  }

  function expressRoute(req) {
    const own = req.route ? patternOf(req.route.path) : '';
    if (!own) return '';
    const context = requests.getStore();
    const base = req.baseUrl ? (context && context.mounts.get(req.baseUrl)) || '/*' : '';
    return own === '/' && base ? base : base + own;
  }

  function patchExpressLayer(layer, module) {
    const proto = layer && layer.prototype;
    if (!proto) return undefined;
    const notingNext = (req, next) => function nextWithIssueNote(error) {
      if (error && error !== 'route' && error !== 'router') {
        note(error, { route: quietly(expressRoute)(req) });
      }
      return next.apply(this, arguments);
    };
    for (const name of ['handle_request', 'handleRequest']) {
      const handle = proto[name];
      if (typeof handle !== 'function') continue;
      proto[name] = function handleWithIssueNote(req, res, next) {
        if (!this.route) quietly(rememberMount)(this, req);
        return handle.call(this, req, res, notingNext(req, next));
      };
    }
    for (const name of ['handle_error', 'handleError']) {
      const handle = proto[name];
      if (typeof handle !== 'function') continue;
      proto[name] = function handleErrorWithIssueNote(error, req, res, next) {
        return handle.call(this, error, req, res, notingNext(req, next));
      };
    }
    const match = proto.match;
    if (typeof match === 'function') {
      proto.match = function matchWithIssueNote() {
        if (!this.route) quietly(noteMatch)(this);
        return match.apply(this, arguments);
      };
    }
    if (!module || module.exports !== layer) return undefined;
    module.exports = new Proxy(layer, {
      construct(target, args, newTarget) {
        const made = Reflect.construct(target, args, newTarget);
        quietly(() => layerPatterns.set(made, args[0]))();
        return made;
      },
    });
    return module.exports;
  }

  // reply.js reads handleError off this module once, right after loading it.
  function patchFastifyErrors(exported) {
    const handleError = exported && exported.handleError;
    if (typeof handleError !== 'function') return;
    exported.handleError = function handleErrorWithIssueNote(reply, error) {
      quietly(() => {
        const request = reply.request;
        const route = (request.routeOptions && request.routeOptions.url) || request.routerPath;
        note(error, { route: patternOf(route) });
      })();
      return handleError.apply(this, arguments);
    };
  }

  function noteNext(error, details) {
    note(error, { always: true, route: details && typeof details.routePath === 'string' ? details.routePath : '' });
  }

  function patchNextServer(exported) {
    const proto = exported && exported.default && exported.default.prototype;
    const report = proto && proto.instrumentationOnRequestError;
    if (typeof report !== 'function') return;
    proto.instrumentationOnRequestError = function reportWithIssueNote(error, req, details) {
      noteNext(error, details);
      return report.apply(this, arguments);
    };
  }

  // Next's exports here are fixed getters, so the module gets a new exports
  // object that carries the others over.
  function patchNextInstrumentation(exported, module) {
    const report = exported && exported.instrumentationOnRequestError;
    if (typeof report !== 'function' || !module || module.exports !== exported) return exported;
    const replacement = {};
    for (const key of Object.getOwnPropertyNames(exported)) {
      if (key === 'instrumentationOnRequestError') continue;
      Object.defineProperty(replacement, key, Object.getOwnPropertyDescriptor(exported, key));
    }
    replacement.instrumentationOnRequestError = function reportWithIssueNote(projectDir, distDir, error, req, details) {
      noteNext(error, details);
      return report.apply(this, arguments);
    };
    module.exports = replacement;
    return replacement;
  }

  const targets = {
    layer: { package: /[\\/](?:express|router)[\\/]/, patch: patchExpressLayer },
    'error-handler': { package: /[\\/]fastify[^\\/]*[\\/]lib[\\/]/, patch: patchFastifyErrors },
    'base-server': { package: /[\\/]next[^\\/]*[\\/]dist[\\/]/, patch: patchNextServer },
    'instrumentation-globals.external': { package: /[\\/]next[^\\/]*[\\/]dist[\\/]/, patch: patchNextInstrumentation },
  };
  const wanted = /(?:^|[\\/])(layer|error-handler|base-server|instrumentation-globals\.external)(?:\.js)?$/;
  const patched = new WeakSet();
  const load = Module._load;
  Module._load = function loadWithIssueCapture(request, parent, isMain) {
    const exported = load.apply(this, arguments);
    const match = typeof request === 'string' ? wanted.exec(request) : null;
    if (!match || !exported || patched.has(exported)) return exported;
    try {
      const filename = Module._resolveFilename(request, parent, isMain);
      const target = targets[match[1]];
      if (!target.package.test(filename)) return exported;
      const result = target.patch(exported, Module._cache[filename]) || exported;
      patched.add(exported);
      patched.add(result);
      return result;
    } catch (_) {
      return exported;
    }
  };

  // Hono 5 ships only as ES modules, which Module._load cannot patch, so its
  // two error call sites get a note() call as they load. Module hooks change
  // how Node loads every module, so they are installed only when the app has
  // Hono (Node 22.15 and later).
  const honoErrorSites = [
    { file: /[\\/]hono[^\\/]*[\\/]dist[\\/](?:cjs[\\/])?compose\.js$/, find: /(\w+) = await onError\((\w+), context\)/, note: (m) => `${m[1]} = await (${honoNote}(${m[2]}, context), onError(${m[2]}, context))` },
    { file: /[\\/]hono[^\\/]*[\\/]dist[\\/](?:cjs[\\/])?hono-base\.js$/, find: /(#?handleError\()(\w+), (\w+)(\) \{)/, note: (m) => `${m[1]}${m[2]}, ${m[3]}${m[4]} ${honoNote}(${m[2]}, ${m[3]});` },
  ];
  const honoNote = 'globalThis[Symbol.for("gregale.issueCapture.hono")]';
  function patchHonoSource(filename, source) {
    for (const site of honoErrorSites) {
      if (!site.file.test(filename)) continue;
      const match = site.find.exec(source);
      if (match) return source.replace(site.find, () => site.note(match));
    }
    return source;
  }

  if (typeof Module.registerHooks === 'function' && appHasPackage('hono')) {
    Object.defineProperty(globalThis, Symbol.for('gregale.issueCapture.hono'), {
      enumerable: false,
      value: quietly((error, c) => note(error, { route: honoRoute(c) })),
    });
    try {
      Module.registerHooks({
        load(url, context, nextLoad) {
          const result = nextLoad(url, context);
          if (!/[\\/]hono[^\\/]*[\\/]dist[\\/]/.test(url)) return result;
          try {
            if (!result.source) return result;
            const source = typeof result.source === 'string' ? result.source : Buffer.from(result.source).toString('utf8');
            const next = patchHonoSource(url, source);
            return next === source ? result : Object.assign({}, result, { source: next });
          } catch (_) {
            return result;
          }
        },
      });
    } catch (_) { /* Hono errors stay unreported; the app is unaffected */ }
  }

  function honoRoute(c) {
    try {
      const symbol = Object.getOwnPropertySymbols(Object.getPrototypeOf(c.req))
        .concat(Object.getOwnPropertySymbols(c.req)).find((s) => Array.isArray(c.req[s]));
      const routes = symbol ? c.req[symbol][0].map((entry) => entry[0][1]) : c.req.matchedRoutes;
      // Middleware is registered for "/*"; the handler's own pattern is last.
      return patternOf(routes[routes.length - 1].path);
    } catch (_) {
      return '';
    }
  }

  function appHasPackage(name) {
    const starts = [process.cwd()];
    if (process.argv[1]) starts.push(path.dirname(path.resolve(process.argv[1])));
    for (let dir of starts) {
      for (;;) {
        if (fs.existsSync(path.join(dir, 'node_modules', name, 'package.json'))) return true;
        const parent = path.dirname(dir);
        if (parent === dir) break;
        dir = parent;
      }
    }
    return false;
  }

  // Same rule as the restore reseed preload: only a script that resolves into
  // a package manager's own install is a launcher.
  function isPackageManagerLauncher(main) {
    if (!main) return false;
    let real;
    try {
      real = require('fs').realpathSync(main);
    } catch (_) {
      return false;
    }
    return /[\\/]node_modules[\\/](npm[\\/]bin[\\/](npm|npx)-cli\.js|corepack[\\/]dist[\\/](yarn|yarnpkg|pnpm|pnpx|npm|npx|corepack)\.js|yarn[\\/]bin[\\/]yarn\.c?js|pnpm[\\/]bin[\\/](pnpm|pnpx)\.c?js)$/.test(real);
  }
})();
