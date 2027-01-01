#!/usr/bin/env node
// gregale-browser — the sandbox browser (ADR-20261112121456 phase 2,
// ADR-20261027090014 §4.3). It starts headless Chromium with its DevTools
// protocol (CDP) on 127.0.0.1:9221 and serves CDP on 127.0.0.1:9222 through a
// relay, the port a session exposes at its preview URL.
//
// The relay exists because a preview request keeps its preview host as Host,
// and Chromium refuses DevTools requests whose Host is not localhost or an
// address. The relay sends Chromium Host: 127.0.0.1:9221 and rewrites the
// WebSocket URLs Chromium answers with to the caller's host, so
// `chromium.connectOverCDP(previewURL, {headers})` works from outside.
//
// Usage:
//   gregale-browser [--live-viewers N] [--live-fps N] [-- chromium flags...]
//                                            start; runs until Chromium exits;
//                                            serves the live view on the next
//                                            port (ADR-20261128180713 §1)
//                                            unless --live-viewers is 0
//   gregale-browser --wait [seconds]         exit 0 once CDP answers
//   gregale-browser profile-save             copy the profile, without its
//                                            caches and with its cookies,
//                                            to the profile area's save/
//                                            (ADR-20261128180713 §2)
//   gregale-browser profile-save-clear       remove the copy once it is archived
//   gregale-browser profile-load             restart Chromium on the profile
//                                            in the profile area's load/
//   gregale-browser profile-handback         print and clear whether a person
//                                            handed back control since
//   gregale-browser act help_status [--arm]  open (--arm) or read a hosted
//                                            run's wait for a person
//                                            (ADR-20261223230500 §4)
//   gregale-browser record-on [--max-mb N] [--fps N] [--segment-sec N]
//                                            turn on the session recording
//                                            (ADR-20261201081510 §1)
//   gregale-browser recording-take [--final] print closed segments for vmmd;
//                                            --final closes the open one
//   gregale-browser recording-ack N...       remove segments vmmd stored
//   gregale-browser --prewarm                start Chromium, wait for it,
//                                            stop it and delete its profile
//                                            (a warm snapshot's capture,
//                                            ADR-20261116182615 §2)
//   gregale-browser fetch [--max-chars N] [--timeout S] -- <url>
//                                            load url in a new tab and print
//                                            {url, final_url, status, title,
//                                            text, truncated} (a browse
//                                            task, ADR-20261116182615 §3)
//   gregale-browser act <kind> [--ref N] [--key K] [--direction up|down]
//                       [--submit] [--max-chars N] [--timeout S]
//                       [--screenshot PATH] [-- value]
//                                            act on the session's page and
//                                            print its snapshot {url, title,
//                                            status, elements, text,
//                                            truncated} (a browser action,
//                                            ADR-20261117065818); kind is
//                                            navigate (value: url), click,
//                                            type (value: text), press,
//                                            scroll, back or snapshot;
//                                            --screenshot also writes the
//                                            viewport as a JPEG to PATH
//                                            (ADR-20261117065818 §5); its
//                                            downloads lists the files the
//                                            browser downloaded since the
//                                            last report (ADR-20261201180101)
//
//   gregale-browser act type_secret --ref N --name N --site HOST...
//                       [--submit] [--code]    types standard input into a
//                                            text field on one of the
//                                            sites (ADR-20261202083459
//                                            amendment 2)
//   gregale-browser act <kind> ... --selector-b64 B64
//                                            name an element action's
//                                            element by CSS selector, not
//                                            --ref; click takes --button
//                                            left|middle|right and --clicks
//                                            1-3; drag takes --to-ref or
//                                            --to-selector-b64; check takes
//                                            --checked true|false; wait
//                                            --for selector|network_idle
//                                            (ADR-20261211201414)
//   gregale-browser act <kind> ... [--dialog accept|dismiss]
//                       [--dialog-text-b64 B64]
//                                            answer the tab's open dialog,
//                                            or the first the action opens;
//                                            the snapshot's dialogs lists
//                                            the dialogs the action saw and
//                                            dialog_open a dialog left open
//                                            (ADR-20261206152828)
//
//   gregale-browser act network|console|network_body|har [--limit N]
//                       [--after SEQ] [--errors] [--level L] [--entry SEQ]
//                       [--path P] [-- url-filter]
//                                            read the session's network and
//                                            console capture, or write it as
//                                            HAR (ADR-20261206083500 §4)
//
//   gregale-browser act storage_state_import --path P [--remove]
//   gregale-browser act request_rules --get | --revision N --rules-b64 B [--resync]
//   gregale-browser act storage_state_export [--path P]
//                                            load a Playwright storageState
//                                            file into the default context,
//                                            or write one (ADR-20261206194509)
//
//   gregale-browser act pdf [--path P] [-- options-json]
//                                            print the active tab to a PDF
//                                            in /workspace with Playwright's
//                                            page.pdf() options in snake
//                                            case (ADR-20261208072512 §2)
//   gregale-browser act extract [--selector-b64 B64]
//                                            print the active tab, or the
//                                            elements a selector matches, as
//                                            {url, title, text, truncated}
//                                            in compact Markdown for an
//                                            extraction (ADR-20261210083758
//                                            §2); no model is called here
//   gregale-browser act <kind> ... --screenshot PATH --full-page
//                                            the screenshot is the whole
//                                            page (ADR-20261208072512 §1)
//
// start saves downloads into /workspace/downloads, each at most
// GREGALE_BROWSER_DOWNLOAD_MAX_MB (vmmd sets the plan's; 0 denies them).
// GREGALE_BROWSER_LOCALE, GREGALE_BROWSER_TIMEZONE and GREGALE_BROWSER_GEO
// (lat,long,accuracy) set what pages see (ADR-20261204171327 §3);
// GREGALE_BROWSER_VIEWPORT (WxH@scale), GREGALE_BROWSER_MOBILE and
// GREGALE_BROWSER_USER_AGENT_B64 set the device they render as
// (ADR-20261205144118 §3). GREGALE_BROWSER_CAPTURE_BODIES=1 keeps bodies in
// the network capture, GREGALE_BROWSER_CAPTURE_BODIES_MB of them
// (ADR-20261206083500 §3). GREGALE_BROWSER_DIALOGS (accept, dismiss or
// leave; auto when unset) is how start answers the pages' JavaScript
// dialogs (ADR-20261206152828 §2).
// GREGALE_BROWSER_REQUEST_RULES_B64 (a JSON list, base64) is the session's
// request rules from its first page (ADR-20261214102716 §3).
//
// Only Node built-ins: it runs from the read-only agent-base drive0.
import { execFile, execFileSync, spawn } from 'node:child_process';
import { accessSync, appendFileSync, constants as fsConstants, cpSync, existsSync, mkdirSync, readFileSync, readdirSync, renameSync, rmSync, statSync, statfsSync, writeFileSync } from 'node:fs';
import { createHash, randomUUID } from 'node:crypto';
import http from 'node:http';
import net from 'node:net';
import { join } from 'node:path';

const RELAY_PORT = Number(process.env.GREGALE_BROWSER_PORT || 9222);
const CDP_PORT = RELAY_PORT - 1;
const CDP_HOST = `127.0.0.1:${CDP_PORT}`;

// isLocal reports whether a Host header names this machine, so answers keep
// plain ws:// for callers inside the sandbox.
export function isLocal(host) {
  const name = (host || '').replace(/:\d+$/, '').replace(/^\[|\]$/g, '');
  return name === 'localhost' || name === '127.0.0.1' || name === '::1';
}

// rewriteBody points the WebSocket URLs in a /json answer at the caller's
// host: wss:// through a preview URL, ws:// inside the sandbox.
export function rewriteBody(body, host) {
  if (!host) {
    return body;
  }
  const scheme = isLocal(host) ? 'ws' : 'wss';
  return body.split(`ws://${CDP_HOST}`).join(`${scheme}://${host}`).split(`ws=${CDP_HOST}`).join(`${scheme}=${host}`);
}

// upgradeHead is the WebSocket upgrade request sent to Chromium: the
// caller's request with Host set to Chromium's and Origin dropped.
export function upgradeHead(req) {
  const lines = [`${req.method} ${req.url} HTTP/1.1`, `Host: ${CDP_HOST}`];
  for (let i = 0; i < req.rawHeaders.length; i += 2) {
    const name = req.rawHeaders[i].toLowerCase();
    if (name !== 'host' && name !== 'origin') {
      lines.push(`${req.rawHeaders[i]}: ${req.rawHeaders[i + 1]}`);
    }
  }
  return lines.join('\r\n') + '\r\n\r\n';
}

// relay serves CDP on RELAY_PORT, forwarding to Chromium on CDP_PORT.
export function relay() {
  const server = http.createServer((req, res) => {
    const headers = { ...req.headers, host: CDP_HOST };
    delete headers.origin;
    const up = http.request({ host: '127.0.0.1', port: CDP_PORT, method: req.method, path: req.url, headers }, (cdp) => {
      if (!req.url.startsWith('/json')) {
        res.writeHead(cdp.statusCode, cdp.headers);
        cdp.pipe(res);
        return;
      }
      const chunks = [];
      cdp.on('data', (c) => chunks.push(c));
      cdp.on('end', () => {
        const body = Buffer.from(rewriteBody(Buffer.concat(chunks).toString('utf8'), req.headers.host), 'utf8');
        const out = { ...cdp.headers, 'content-length': String(body.length) };
        delete out['transfer-encoding'];
        res.writeHead(cdp.statusCode, out);
        res.end(body);
      });
    });
    up.on('error', () => {
      res.writeHead(502, { 'content-type': 'text/plain' });
      res.end('gregale-browser: Chromium is not answering\n');
    });
    req.pipe(up);
  });
  server.on('upgrade', (req, socket, head) => {
    const cdp = net.connect(CDP_PORT, '127.0.0.1', () => {
      cdp.write(upgradeHead(req));
      if (head.length > 0) {
        cdp.write(head);
      }
      cdp.pipe(socket);
      socket.pipe(cdp);
    });
    const close = () => {
      cdp.destroy();
      socket.destroy();
    };
    cdp.on('error', close);
    socket.on('error', close);
  });
  server.listen(RELAY_PORT, '127.0.0.1');
  return server;
}

function chromiumPath() {
  for (const p of [process.env.GREGALE_BROWSER_CHROMIUM, '/usr/bin/chromium', '/usr/bin/chromium-browser']) {
    if (existsSync(p)) {
      return p;
    }
  }
  throw new Error('gregale-browser: no Chromium in this image');
}

function versionOK(port) {
  return new Promise((resolve) => {
    const req = http.get({ host: '127.0.0.1', port, path: '/json/version', timeout: 1000 }, (res) => {
      res.resume();
      resolve(res.statusCode === 200);
    });
    req.on('error', () => resolve(false));
    req.on('timeout', () => {
      req.destroy();
      resolve(false);
    });
  });
}

async function waitFor(port, seconds) {
  const deadline = Date.now() + seconds * 1000;
  while (Date.now() < deadline) {
    if (await versionOK(port)) {
      return true;
    }
    await new Promise((r) => setTimeout(r, 200));
  }
  return false;
}

function profileDir() {
  return process.env.GREGALE_BROWSER_PROFILE || '/tmp/gregale-browser';
}

// desktopUserAgent is the user agent desktop Chrome on Linux sends, for the
// Chromium whose --version printed text: Chromium otherwise says
// HeadlessChrome, which sites refuse or degrade (ADR-20261202083459 §2). It
// disguises nothing else. Without a version it answers ''.
export function desktopUserAgent(text) {
  const m = /(\d+)\.\d+\.\d+\.\d+/.exec(String(text));
  return m ? `Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/${m[1]}.0.0.0 Safari/537.36` : '';
}

let userAgent;

// browserIdentityArgs are the flags that make the browser an ordinary
// desktop Chrome: its user agent, and no navigator.webdriver.
export function browserIdentityArgs(ua) {
  return [...(ua ? [`--user-agent=${ua}`] : []), '--disable-blink-features=AutomationControlled'];
}

function chromiumUserAgent(path) {
  if (userAgent === undefined) {
    try {
      userAgent = desktopUserAgent(execFileSync(path, ['--version'], { encoding: 'utf8', timeout: 10_000 }));
    } catch {
      userAgent = '';
    }
  }
  return userAgent;
}

// EGRESS_CA_SPKI is where guest-init's egress_trust writes the session's
// broker CA key hash (ADR-20261208174206 §5).
export const EGRESS_CA_SPKI = '/etc/gregale/egress-ca.spki';

// egressTrustArgs trusts the session's broker CA, so the agent egress
// gateway can terminate TLS for the session's brokered hosts. Without
// brokered credentials there is no file and no flag.
export function egressTrustArgs(path = EGRESS_CA_SPKI) {
  let hash = '';
  try {
    hash = readFileSync(path, 'utf8').trim();
  } catch {
    return [];
  }
  return /^[A-Za-z0-9+/]{43}=$/.test(hash) ? [`--ignore-certificate-errors-spki-list=${hash}`] : [];
}

// launch starts Chromium with CDP on CDP_PORT, detached in a session of its own
// when asked.
function launch(profile, extra, settings = localeSettings(), { detached = false, env: more = {} } = {}) {
  mkdirSync(profile, { recursive: true });
  // --no-sandbox: the microVM is the sandbox, and the guest has no user
  // namespaces for Chromium's own. The background flags keep Chromium from
  // calling home (updates, sync, metrics) through the session's egress.
  const args = ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--no-first-run',
    '--no-default-browser-check', windowSizeArg(settings), '--disable-background-networking', '--disable-component-update', '--disable-sync',
    '--disable-domain-reliability', '--metrics-recording-only', '--no-pings', '--remote-debugging-address=127.0.0.1', `--remote-debugging-port=${CDP_PORT}`,
    '--remote-allow-origins=*', `--user-data-dir=${profile}`, ...browserIdentityArgs(chromiumUserAgent(chromiumPath())),
    ...localeArgs(settings), ...egressTrustArgs(), ...extra, 'about:blank'];
  const env = { ...process.env, ...localeEnv(settings), ...more };
  return spawn(chromiumPath(), args, { stdio: ['ignore', 'inherit', 'inherit'], env, detached });
}

// localeSettings reads the session's locale, timezone and location from
// the start command's environment (ADR-20261204171327 §3). vmmd checked
// them; a value that does not match its pattern here is left out.
export function localeSettings(env = process.env) {
  const out = {};
  const locale = env.GREGALE_BROWSER_LOCALE || '';
  if (/^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$/.test(locale)) {
    out.locale = locale;
  }
  const tz = env.GREGALE_BROWSER_TIMEZONE || '';
  if (tz.length <= 64 && /^[A-Za-z][A-Za-z0-9_+-]*(\/[A-Za-z0-9_+-]+){0,2}$/.test(tz)) {
    out.timezone = tz;
  }
  const geo = (env.GREGALE_BROWSER_GEO || '').split(',').map(Number);
  if (geo.length === 3 && geo.every(Number.isFinite) && Math.abs(geo[0]) <= 90 && Math.abs(geo[1]) <= 180 && geo[2] >= 1 && geo[2] <= 100000) {
    out.geo = { latitude: geo[0], longitude: geo[1], accuracy: geo[2] };
  }
  return { ...out, ...deviceSettings(env) };
}

// deviceSettings reads the session's device from the start command's
// environment (ADR-20261205144118 §3): its viewport and whether it is
// mobile, and its user agent ({chrome} is Chromium's version). vmmd checked
// them; a value out of bounds here is left out.
export function deviceSettings(env = process.env) {
  const out = {};
  const m = /^(\d{3,4})x(\d{3,4})@(\d+(?:\.\d+)?)$/.exec(env.GREGALE_BROWSER_VIEWPORT || '');
  if (m) {
    const [width, height, scale] = [Number(m[1]), Number(m[2]), Number(m[3])];
    if (width >= 240 && width <= 3840 && height >= 240 && height <= 2160 && scale >= 1 && scale <= 4) {
      out.viewport = { width, height, scale, mobile: env.GREGALE_BROWSER_MOBILE === '1' };
    }
  }
  if (env.GREGALE_BROWSER_USER_AGENT_B64) {
    const ua = Buffer.from(env.GREGALE_BROWSER_USER_AGENT_B64, 'base64').toString('latin1');
    if (ua.length >= 1 && ua.length <= 512 && /^[\x20-\x7e]+$/.test(ua)) {
      out.userAgent = ua;
    }
  }
  return out;
}

// windowSizeArg is Chromium's window for settings: the session's viewport,
// else 1280×800.
export function windowSizeArg(settings) {
  const v = settings.viewport;
  return v ? `--window-size=${v.width},${v.height}` : '--window-size=1280,800';
}

// sessionViewport is the size pages start at: the session's viewport, else
// 1280×800. The live view starts there and then follows the frames.
export function sessionViewport(settings = deviceSettings()) {
  const v = settings.viewport;
  return v ? { width: v.width, height: v.height } : { width: 1280, height: 800 };
}

// deviceUserAgent is template with {chrome} replaced by the Chromium
// version desktopUA names (desktopUserAgent's), for a device user agent
// that keeps the session's real version.
//
// Without a version it answers '' when template needs one: no override
// beats a user agent with a hole in it.
export function deviceUserAgent(template, desktopUA) {
  const version = chromiumVersion(desktopUA);
  if (!version && template.includes('{chrome}')) {
    return '';
  }
  return template.replaceAll('{chrome}', version);
}

// chromiumVersion is the full version desktopUA (desktopUserAgent's) names,
// or ''.
function chromiumVersion(desktopUA) {
  return /Chrome\/(\d+\.\d+\.\d+\.\d+)/.exec(desktopUA || '')?.[1] || '';
}

// userAgentMetadata is the client-hints identity (Sec-CH-UA-*,
// navigator.userAgentData) for an Android device user agent, so the hints
// say what the user agent says. Any other user agent gets none: Chromium then
// sends no client hints, as Chrome on iOS (WebKit) does not either.
export function userAgentMetadata(ua, desktopUA) {
  const android = /\(Linux; Android ([\d.]+); ([^)]+)\)/.exec(ua);
  const version = chromiumVersion(desktopUA);
  if (!android || !version) {
    return null;
  }
  const major = version.split('.')[0];
  return {
    brands: [{ brand: 'Chromium', version: major }, { brand: 'Not_A Brand', version: '24' }],
    fullVersionList: [{ brand: 'Chromium', version }, { brand: 'Not_A Brand', version: '24.0.0.0' }],
    platform: 'Android', platformVersion: android[1], architecture: '', model: android[2], mobile: /\bMobile\b/.test(ua),
  };
}

// VIEWPORT_SCREENSHOT is Page.captureScreenshot's for the viewport: no clip
// and no scale. The session's device metrics are set by watchLocale's
// DevTools session, not by the action's, and the action's sees the page at
// one image pixel per CSS pixel whatever the device's density: an iPhone's
// viewport comes back 393x852. A clip must stay out: Chromium captures a
// clip under the capturing session's own device metrics and then restores
// them, and the action's session has none, so the capture came back a third
// of the size (131x284) and left the page without its device metrics
// (devicePixelRatio 1) until the next navigation.
export const VIEWPORT_SCREENSHOT = Object.freeze({ format: 'jpeg', quality: 70 });

// writeScreenshot writes a Page.captureScreenshot answer's JPEG to path and
// answers the snapshot's screenshot fields.
function writeScreenshot(path, shot) {
  const image = Buffer.from(shot.data, 'base64');
  writeFileSync(path, image, { mode: 0o600 });
  return { screenshot_bytes: image.length };
}

// The full-page screenshot's bounds (ADR-20261208072512 §1), as
// api.SandboxScreenshotFullPageMaxPx and api.SandboxScreenshotMaxBytes: a
// side is at most FULL_PAGE_MAX_PX CSS pixels, and the JPEG is captured at
// each of FULL_PAGE_QUALITIES in turn until it is within
// SCREENSHOT_MAX_BYTES.
export const FULL_PAGE_MAX_PX = 16_384;
export const SCREENSHOT_MAX_BYTES = 1 << 20;
export const FULL_PAGE_QUALITIES = [70, 55, 40];

// fullPageParams are Page.captureScreenshot's for the whole of a page whose
// content is size CSS pixels, at quality, one image pixel per CSS pixel;
// clipped says whether a side was cut. Chromium renders
// the clip at device pixels before scaling it down, so a side is at most
// max device pixels: max / dpr CSS pixels on a high-DPR device.
export function fullPageParams(size, dpr, quality, max = FULL_PAGE_MAX_PX) {
  const scale = dpr > 1 ? dpr : 1;
  const cap = Math.max(1, Math.floor(max / scale));
  const side = (v) => Math.max(1, Math.min(Math.ceil(Number(v) || 0), cap));
  const width = side(size && size.width);
  const height = side(size && size.height);
  return {
    params: { format: 'jpeg', quality, captureBeyondViewport: true,
      clip: { x: 0, y: 0, width, height, scale: 1 / scale } },
    clipped: !!size && (size.width > cap || size.height > cap),
  };
}

// deviceShots captures a page on the DevTools session that set its device
// metrics: watchLocale puts each such page in, by target ID, and act asks
// for it over the capture socket. Only there does a clip keep the metrics.
export function deviceShots() {
  const pages = new Map();
  return {
    attach: (tab, capture) => pages.set(tab, capture),
    detach: (tab) => pages.delete(tab),
    // capture answers the JPEG as base64, or null for a page that has no
    // device metrics of the session's.
    capture: async (tab, params) => (pages.has(tab) ? (await pages.get(tab)(params)).data : null),
  };
}

// captureClip captures params, which hold a clip, of the tab: on its device
// session when it has one, whatever its density, else on cdp, where the page
// is already at one image pixel per CSS pixel and the clip is not scaled. A
// start that does not answer leaves the capture to cdp too: the action has
// run by now, and its result must not be lost to its screenshot.
async function captureClip(cdp, tab, params) {
  const { data } = await captureWrite('/device-screenshot', { tab, params }).catch(() => ({}));
  if (data) {
    return { data };
  }
  return cdp.send('Page.captureScreenshot', { ...params, clip: { ...params.clip, scale: 1 } });
}

// fullPageScreenshot captures the whole page on cdp into path, lowering the
// JPEG quality until it fits, and answers the snapshot's screenshot fields:
// screenshot_too_large (and no file) when it never does.
async function fullPageScreenshot(cdp, tab, view, path) {
  const metrics = await cdp.send('Page.getLayoutMetrics');
  const size = metrics.cssContentSize || metrics.contentSize;
  const out = {};
  for (const quality of FULL_PAGE_QUALITIES) {
    const { params, clipped } = fullPageParams(size, view ? view.dpr : 1, quality);
    if (clipped) {
      out.screenshot_clipped = true;
    }
    const shot = await captureClip(cdp, tab, params);
    if (Buffer.byteLength(shot.data, 'base64') <= SCREENSHOT_MAX_BYTES) {
      return { ...out, ...writeScreenshot(path, shot) };
    }
  }
  return { ...out, screenshot_too_large: true };
}

// userAgentPlatform is navigator.platform for a user agent's device, or ''
// to keep Chromium's.
export function userAgentPlatform(ua) {
  if (/\biPhone\b/.test(ua)) {
    return 'iPhone';
  }
  if (/\biPad\b/.test(ua)) {
    return 'iPad';
  }
  return /\bAndroid\b/.test(ua) ? 'Linux armv8l' : '';
}

// localeEnv is Chromium's environment for settings: TZ, every page's zone.
// (LANG does not move headless Chromium's Intl locale: the override does.)
export function localeEnv(settings) {
  return settings.timezone ? { TZ: settings.timezone } : {};
}

// localeArgs are Chromium's flags for settings: its UI language, which
// navigator.language follows, and its Accept-Language header.
export function localeArgs(settings) {
  if (!settings.locale) {
    return [];
  }
  const lang = settings.locale.split('-')[0];
  const accept = lang === settings.locale ? settings.locale : `${settings.locale},${lang}`;
  return [`--lang=${settings.locale}`, `--accept-lang=${accept}`];
}

// localePageCommands are the DevTools commands that give one page of the
// browser's default context the session's settings before it runs: the
// locale (headless Chromium formats Intl in en-US whatever --lang says) and
// the location. The zone needs none: TZ sets it for every page.
//
// They also emulate the session's device (ADR-20261205144118 §3): its
// viewport, touch for a mobile one, and its user agent, which settings
// carries with {chrome} already replaced.
export function localePageCommands(settings) {
  const out = [];
  if (settings.locale) {
    out.push(['Emulation.setLocaleOverride', { locale: settings.locale }]);
  }
  if (settings.geo) {
    out.push(['Emulation.setGeolocationOverride', settings.geo]);
  }
  const v = settings.viewport;
  if (v) {
    out.push(['Emulation.setDeviceMetricsOverride', { width: v.width, height: v.height, deviceScaleFactor: v.scale, mobile: v.mobile,
      screenWidth: v.width, screenHeight: v.height }]);
    if (v.mobile) {
      out.push(['Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 5 }]);
    }
  }
  if (settings.userAgent) {
    const ua = { userAgent: settings.userAgent };
    const platform = userAgentPlatform(settings.userAgent);
    if (platform) {
      ua.platform = platform;
    }
    if (settings.locale) {
      // The override replaces Accept-Language too: keep the session's.
      ua.acceptLanguage = localeArgs(settings)[1].slice('--accept-lang='.length);
    }
    if (settings.userAgentMetadata) {
      ua.userAgentMetadata = settings.userAgentMetadata;
    }
    out.push(['Emulation.setUserAgentOverride', ua]);
  }
  return out;
}

// localeOwnsPage reports whether watchLocale sets a page's overrides: only
// in the browser's default context. A context a client created (Playwright's
// newContext) keeps its own locale and location, because Blink lets one
// DevTools client hold a locale override and refuses a second.
export function localeOwnsPage(targetInfo, createdContexts) {
  return targetInfo?.type === 'page' && !createdContexts.includes(targetInfo.browserContextId);
}

// localeWatch is watchLocale's progress: attached() resolves once its
// current connection has attached and granted (at once without settings),
// so start and a profile load wait for it before pages can open.
const localeWatch = {
  generation: 0,
  waiters: [],
  done: true,
  attached() {
    return this.done ? Promise.resolve() : new Promise((r) => this.waiters.push(r));
  },
  set(done) {
    this.done = done;
    if (done) {
      this.waiters.splice(0).forEach((r) => r());
    }
  },
};

// watchLocale keeps every page the browser opens at the session's location,
// reconnecting after Chromium restarts (a profile load). It attaches to
// each page as it is created, paused, sets the override and lets it run;
// a page whose override failed still runs. The location permission is
// granted to every origin: the page still asks for it. It also feeds every
// page's network and console events, in every context, into capture
// (ADR-20261206083500 §1), with a page's iframes and dedicated workers.
export async function watchLocale(port = CDP_PORT, settings = localeSettings(), capture = captureStore(), dialogs = dialogStore(), rules = requestRuleStore(),
  shots = deviceShots()) {
  const desktopUA = settings.userAgent ? chromiumUserAgent(chromiumPath()) : '';
  const ua = settings.userAgent ? deviceUserAgent(settings.userAgent, desktopUA) : '';
  const commands = localePageCommands({ ...settings, userAgent: ua, userAgentMetadata: ua ? userAgentMetadata(ua, desktopUA) : null });
  localeWatch.set(false);
  for (;;) {
    try {
      const version = await cdpJSON(port, 'GET', '/json/version');
      const ws = await connect(version);
      const closed = new Promise((r) => ws.addEventListener('close', r, { once: true }));
      const cdp = cdpSession(ws);
      const tabOf = new Map();
      // clientPage: the session's page is in a context a CDP client created
      // (ADR-20261206152828 §1); roots are the page sessions themselves.
      const clientPage = new Map();
      const roots = new Set();
      dialogs.reset();
      rules.reset();
      watchCapture(cdp, tabOf, capture);
      watchRequestRules(cdp, rules, capture);
      watchDialogs(cdp, tabOf, dialogs, (s) => clientPage.get(s) || false);
      cdp.on('Page.frameNavigated', ({ frame }, s) => {
        if (s && !clientPage.get(s) && frame && !frame.parentId) {
          capture.visit(frame.url);
        }
      });
      const apply = (list, sessionId) => Promise.all(list.map(([m, p]) => cdp.send(m, p, sessionId).catch(() => {})));
      cdp.on('Target.attachedToTarget', ({ sessionId, targetInfo, waitingForDebugger }, parent) => {
        const run = () => {
          if (waitingForDebugger) {
            cdp.send('Runtime.runIfWaitingForDebugger', {}, sessionId).catch(() => {});
          }
        };
        const type = targetInfo?.type;
        if (parent) {
          // A page's own child: an out-of-process iframe or a worker.
          tabOf.set(sessionId, tabOf.get(parent) || '');
          clientPage.set(sessionId, clientPage.get(parent) || false);
          if (type !== 'iframe' && type !== 'worker') {
            run();
            return;
          }
          const child = [...capturePageCommands(type, capture.bodies, capture.bodiesMax), ...rules.pageCommands()];
          rules.attach(sessionId, (m, p, s) => cdp.send(m, p, s));
          withinMs(apply(type === 'iframe' ? [...child, DIALOG_PAGE_COMMAND] : child, sessionId), 5_000).finally(run);
          return;
        }
        if (type !== 'page') {
          run();
          return;
        }
        tabOf.set(sessionId, targetInfo.targetId);
        roots.add(sessionId);
        rules.attach(sessionId, (m, p, s) => cdp.send(m, p, s));
        // Target.getBrowserContexts lists the contexts clients created, not
        // the default one.
        const own = cdp.send('Target.getBrowserContexts')
          .then((r) => r.browserContextIds || [], () => [])
          .then((created) => {
            const owns = localeOwnsPage(targetInfo, created);
            clientPage.set(sessionId, !owns);
            if (owns && settings.viewport) {
              shots.attach(targetInfo.targetId, (params) => cdp.send('Page.captureScreenshot', params, sessionId));
            }
            return owns ? commands : [];
          });
        // The page runs once its overrides, capture and dialog watch are
        // applied, or after 5 s if one never answers, so no page stays
        // paused for good.
        withinMs(own.then((list) => apply([...capturePageCommands(type, capture.bodies, capture.bodiesMax), ...rules.pageCommands(), DIALOG_PAGE_COMMAND, ...list],
          sessionId)), 5_000).finally(run);
      });
      cdp.on('Target.detachedFromTarget', ({ sessionId }) => {
        if (roots.delete(sessionId)) {
          dialogs.gone(tabOf.get(sessionId));
          shots.detach(tabOf.get(sessionId));
        }
        tabOf.delete(sessionId);
        clientPage.delete(sessionId);
        rules.detach(sessionId);
      });
      if (settings.geo) {
        await cdp.send('Browser.grantPermissions', { permissions: ['geolocation'] });
      }
      await cdp.send('Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: true, flatten: true });
      localeWatch.set(true);
      await closed;
      localeWatch.set(false);
    } catch {
      // Chromium is starting or restarting.
    }
    await new Promise((r) => setTimeout(r, 250));
  }
}

// withinMs resolves when p does or after ms, whichever is first.
function withinMs(p, ms) {
  return Promise.race([p, new Promise((r) => setTimeout(r, ms))]);
}

// prewarmLeftovers lists the live processes of the prewarm's Chromium, whose
// session leader was leader: those in its session, and those that left it but
// carry the prewarm's mark in their environment. A zombie holds no memory, so
// it does not count. Without /proc (a developer's Mac) it knows only the group.
function prewarmLeftovers(leader, mark) {
  if (!existsSync('/proc/self/stat')) {
    try {
      process.kill(-leader, 0);
      return [-leader];
    } catch {
      return [];
    }
  }
  return readdirSync('/proc').filter((n) => /^\d+$/.test(n)).map(Number).filter((pid) => {
    try {
      const stat = readFileSync(`/proc/${pid}/stat`, 'latin1');
      const [state, , , session] = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
      return !'ZX'.includes(state) && (Number(session) === leader || readFileSync(`/proc/${pid}/environ`, 'latin1').includes(mark));
    } catch {
      return false; // it ended meanwhile, or is another user's
    }
  });
}

// stopPrewarmLeftovers kills what outlived the prewarm's Chromium and fails
// when something still runs after 5 s.
async function stopPrewarmLeftovers(leader, mark) {
  const deadline = Date.now() + 5000;
  for (;;) {
    const left = prewarmLeftovers(leader, mark);
    if (left.length === 0) {
      return;
    }
    if (Date.now() > deadline) {
      throw new Error(`gregale-browser: processes outlived the prewarm: ${left.join(' ')}`);
    }
    for (const pid of left) {
      try {
        process.kill(pid, 'SIGKILL');
      } catch {
        // It ended meanwhile.
      }
    }
    await new Promise((r) => setTimeout(r, 50));
  }
}

// prewarm runs Chromium once and stops it, leaving its files in the page
// cache and nothing running or written: a snapshot captured afterwards has
// no Chromium state two restores could share (CLAUDE.md invariant 5).
// Chromium's helpers can outlive it, so they are stopped before the profile
// they write to is removed.
async function prewarm() {
  const profile = profileDir();
  const mark = `GREGALE_BROWSER_PREWARM=${randomUUID()}`;
  const [name, value] = mark.split('=');
  const chromium = launch(profile, [], localeSettings(), { detached: true, env: { [name]: value } });
  const exited = new Promise((r) => chromium.on('exit', r));
  const ok = await waitFor(CDP_PORT, 60);
  chromium.kill('SIGTERM');
  const killer = setTimeout(() => chromium.kill('SIGKILL'), 10_000);
  await exited;
  clearTimeout(killer);
  await stopPrewarmLeftovers(chromium.pid, mark);
  rmSync(profile, { recursive: true, force: true });
  if (!ok) {
    console.error('gregale-browser: Chromium did not answer on its DevTools port within 60 s');
    process.exit(1);
  }
  console.log('gregale-browser: prewarmed');
}

async function start(extra, live = { viewers: 5, fps: 10 }) {
  // A profile load restarts Chromium in place (SIGUSR2): its exit then is
  // not the browser's end.
  let chromium;
  let reloading = false;
  const run = () => {
    chromium = launch(profileDir(), extra);
    chromium.on('exit', (code, signal) => {
      if (!reloading) {
        process.exit(code ?? (signal ? 1 : 0));
      }
    });
    return chromium;
  };
  run();
  for (const sig of ['SIGINT', 'SIGTERM']) {
    process.on(sig, () => chromium.kill(sig));
  }
  if (!(await waitFor(CDP_PORT, 30))) {
    chromium.kill('SIGKILL');
    console.error('gregale-browser: Chromium did not answer on its DevTools port within 30 s');
    process.exit(1);
  }
  mkdirSync(stateDir(), { recursive: true, mode: 0o700 });
  writeFileSync(join(stateDir(), 'browser.pid'), String(process.pid), { mode: 0o600 });
  process.on('SIGUSR2', () => {
    if (reloading) {
      return;
    }
    reloading = true;
    const done = async (status) => {
      // The reloaded browser's pages get the session's location first.
      await withinMs(localeWatch.attached(), 10_000);
      reloading = false;
      writeFileSync(join(stateDir(), 'reloaded'), JSON.stringify(status), { mode: 0o600 });
    };
    reloadProfile(chromium, run).then(done, (err) => {
      // A load that failed part way still leaves a browser running, on
      // whatever profile it got, and profile-load gets the failure.
      if (chromium.exitCode !== null || chromium.signalCode !== null) {
        run();
      }
      done({ ok: false, error: `the profile was not loaded: ${err.message}` });
    });
  });
  const secrets = secretStore();
  rmSync(secretsMarker(), { force: true });
  scrubTimeline = secrets.scrub;
  const capture = captureStore({ ...captureSettings(), scrub: secrets.scrub, scrubBase64: secrets.scrubBase64 });
  const dialogs = dialogStore({ ...dialogSettings(), humanControl: () => heldControl(),
    log: (e) => {
      capture.console(e.tab, { time: Date.now(), level: 'info', source: 'dialog', text: dialogText(e), url: e.url, line: 0 });
      recordEvent('dialog', { type: e.type, answer: e.answer, by: e.by });
    } });
  const rules = requestRuleStore({ ...requestRulesFromEnv(), dir: stateDir(), signer: requestSignerFromEnv(),
    warn: (text) => capture.console('', { time: Date.now(), level: 'warning', source: 'request_rule', text, url: '', line: 0 }) });
  const shots = deviceShots();
  captureServer(capture, captureSocket(), undefined, dialogs, rules, undefined, shots, secrets);
  watchLocale(CDP_PORT, localeSettings(), capture, dialogs, rules, shots).catch((err) => console.error(`gregale-browser: locale: ${err.message}`));
  // The relay is what the ready check polls: a session is ready once its
  // pages get its location.
  await withinMs(localeWatch.attached(), 10_000);
  relay();
  watchDownloads().catch((err) => console.error(`gregale-browser: downloads: ${err.message}`));
  if (live.viewers > 0) {
    liveServer(LIVE_PORT, { ...live, dialogs });
  }
  recordLoop();
  console.log(`gregale-browser: CDP at http://127.0.0.1:${RELAY_PORT}`);
}

// cdpSession speaks CDP over one WebSocket: send resolves with a command's
// result, and on(method) hears its events with the session they came from.
export function cdpSession(ws) {
  let next = 0;
  const pending = new Map();
  const listeners = new Map();
  ws.addEventListener('message', (ev) => {
    const msg = JSON.parse(typeof ev.data === 'string' ? ev.data : Buffer.from(ev.data).toString('utf8'));
    if (msg.id !== undefined && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) {
        reject(new Error(msg.error.message || 'CDP error'));
      } else {
        resolve(msg.result);
      }
      return;
    }
    // A flattened page's events carry its session; listeners get it too.
    for (const fn of listeners.get(msg.method) || []) {
      fn(msg.params || {}, msg.sessionId);
    }
  });
  ws.addEventListener('close', () => {
    for (const { reject } of pending.values()) {
      reject(new Error('the browser closed the connection'));
    }
    pending.clear();
  });
  return {
    // send sends method; with sessionId, to a page attached through the
    // browser connection (flatten).
    send(method, params = {}, sessionId = undefined) {
      const id = ++next;
      return new Promise((resolve, reject) => {
        pending.set(id, { resolve, reject });
        ws.send(JSON.stringify(sessionId ? { id, method, params, sessionId } : { id, method, params }));
      });
    },
    on(method, fn) {
      listeners.set(method, [...(listeners.get(method) || []), fn]);
    },
  };
}

// fetchArgs reads fetch's flags; the URL comes after --, so it is never a
// flag.
export function fetchArgs(argv) {
  const dash = argv.indexOf('--');
  const flags = dash >= 0 ? argv.slice(0, dash) : argv;
  const url = dash >= 0 ? argv[dash + 1] : undefined;
  const out = { maxChars: 20000, timeout: 60, url };
  for (let i = 0; i < flags.length; i += 2) {
    const value = Number(flags[i + 1]);
    if (!Number.isInteger(value) || value < 1) {
      throw new Error(`gregale-browser fetch: ${flags[i]} needs a positive integer`);
    }
    if (flags[i] === '--max-chars') {
      out.maxChars = value;
    } else if (flags[i] === '--timeout') {
      out.timeout = value;
    } else {
      throw new Error(`gregale-browser fetch: unknown flag ${flags[i]}`);
    }
  }
  if (!url || !/^https?:\/\//i.test(url)) {
    throw new Error('gregale-browser fetch: give an http or https URL after --');
  }
  return out;
}

// pageResult is fetch's output: the page's text cut to maxChars.
export function pageResult(url, finalURL, status, title, text, maxChars) {
  const chars = Array.from(text || '');
  const truncated = chars.length > maxChars;
  return {
    url,
    final_url: finalURL || url,
    status: status || 0,
    title: Array.from(title || '').slice(0, 1024).join(''),
    text: truncated ? chars.slice(0, maxChars).join('') : text || '',
    truncated,
  };
}

const PAGE_TEXT = `({title: document.title, url: location.href,
  text: document.body ? document.body.innerText : (document.documentElement ? document.documentElement.textContent : '')})`;

// navigateThroughNetworkChange navigates, and once more when Chromium drops
// the load with net::ERR_NETWORK_CHANGED. Chromium fails every request in
// flight with it when the guest's network interfaces change (seen on
// production 2027-01-01, on the first page of a run that had waited for an
// approval; what changed the interfaces was not found). The first request
// may have reached the site before it was dropped, so this repeats what a
// person does with a page that failed to load: a link that works once may
// answer the second load as already used. It does not retry when that would
// run past deadline (epoch ms).
export async function navigateThroughNetworkChange(cdp, url, deadline = Infinity, pauseMs = 500) {
  let nav = await cdp.send('Page.navigate', { url });
  if (nav.errorText === 'net::ERR_NETWORK_CHANGED' && Date.now() + pauseMs < deadline) {
    await new Promise((r) => setTimeout(r, pauseMs));
    nav = await cdp.send('Page.navigate', { url });
  }
  return nav;
}

// fetchPage loads url in a new tab of the Chromium on port and reads its
// text once the page loaded, or what it has when the time is nearly up.
export async function fetchPage(port, { url, maxChars, timeout }) {
  const deadline = Date.now() + timeout * 1000;
  const target = await new Promise((resolve, reject) => {
    const req = http.request({ host: '127.0.0.1', port, method: 'PUT', path: '/json/new?about:blank' }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        try {
          resolve(JSON.parse(Buffer.concat(chunks).toString('utf8')));
        } catch {
          reject(new Error('the browser did not open a tab'));
        }
      });
    });
    req.on('error', reject);
    req.end();
  });
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', () => reject(new Error('the browser refused the tab connection')), { once: true });
  });
  const cdp = cdpSession(ws);
  try {
    let frameId;
    let status = 0;
    let loaded;
    const load = new Promise((r) => (loaded = r));
    cdp.on('Page.loadEventFired', () => loaded());
    cdp.on('Network.responseReceived', (p) => {
      if (p.type === 'Document' && (!frameId || p.frameId === frameId)) {
        status = p.response.status;
      }
    });
    await cdp.send('Page.enable');
    await cdp.send('Network.enable');
    const nav = await navigateThroughNetworkChange(cdp, url, deadline - Math.max(2000, timeout * 200));
    if (nav.errorText) {
      throw new Error(`could not load ${url}: ${nav.errorText}`);
    }
    frameId = nav.frameId;
    // Leave a fifth of the time, at least 2 s, to read the page.
    const wait = Math.max(0, deadline - Date.now() - Math.max(2000, timeout * 200));
    await Promise.race([load, new Promise((r) => setTimeout(r, wait))]);
    const { result } = await cdp.send('Runtime.evaluate', { expression: PAGE_TEXT, returnByValue: true });
    const page = result.value || {};
    const out = pageResult(url, page.url, status, page.title, page.text, maxChars);
    const challenge = await detectChallenge(async () => {
      const signals = await cdp.send('Runtime.evaluate', { expression: CHALLENGE_SIGNALS, returnByValue: true });
      return signals.result && signals.result.value;
    });
    if (challenge) {
      out.challenge = challenge;
    }
    return out;
  } finally {
    ws.close();
    http.get({ host: '127.0.0.1', port, path: `/json/close/${target.id}` }).on('error', () => {});
  }
}

// ---- Challenge pages (ADR-20261202083459 §3) -------------------------------
//
// A page that puts a CAPTCHA in front of its content is reported, never
// touched: a person solves it in the live view. CHALLENGE_SIGNALS reads only
// markers: the title, the visible frames' and challenge widgets' origins.
// Scripts alone do not count, since invisible score-based CAPTCHAs load on
// ordinary pages.
export const CHALLENGE_SIGNALS = `(() => {
  const seen = (el) => { const b = el.getBoundingClientRect(); return b.width > 0 && b.height > 0; };
  const frames = Array.from(document.querySelectorAll('iframe[src]')).filter(seen).map((f) => f.src).slice(0, 50);
  const marks = [];
  for (const [sel, provider] of [['#challenge-form,#cf-challenge-running,.cf-turnstile', 'cloudflare'], ['.g-recaptcha', 'recaptcha'],
    ['.h-captcha', 'hcaptcha'], ['#px-captcha', 'perimeterx']]) {
    if (Array.from(document.querySelectorAll(sel)).some(seen)) marks.push(provider);
  }
  return { title: document.title, frames, marks };
})()`;

const CHALLENGE_FRAMES = [
  [/^https:\/\/challenges\.cloudflare\.com\//, 'cloudflare'],
  [/^https:\/\/(www\.)?(google\.com|recaptcha\.net)\/recaptcha\/.*\/(anchor|bframe)/, 'recaptcha'],
  [/^https:\/\/([a-z0-9-]+\.)*hcaptcha\.com\//, 'hcaptcha'],
  [/^https:\/\/([a-z0-9-]+\.)*(arkoselabs\.com|funcaptcha\.com)\//, 'arkose'],
  [/^https:\/\/([a-z0-9-]+\.)*captcha-delivery\.com\//, 'datadome'],
  [/^https:\/\/([a-z0-9-]+\.)*(px-cdn\.net|perimeterx\.net|px-cloud\.net)\//, 'perimeterx'],
];

// detectChallenge reads the page's challenge signals with read. A page that
// navigates while they are read (a challenge page often reloads itself)
// counts as no challenge: the action or fetch it follows still succeeds.
export async function detectChallenge(read) {
  try {
    return classifyChallenge(await read());
  } catch {
    return undefined;
  }
}

// classifyChallenge answers {kind: 'captcha', provider} when the signals show
// a challenge, else undefined.
export function classifyChallenge(signals) {
  if (!signals || typeof signals !== 'object') {
    return undefined;
  }
  const title = String(signals.title || '');
  if (/^just a moment\.\.\.$/i.test(title.trim()) || /^attention required! \| cloudflare$/i.test(title.trim())) {
    return { kind: 'captcha', provider: 'cloudflare' };
  }
  for (const src of Array.isArray(signals.frames) ? signals.frames : []) {
    if (/[?&]size=invisible\b/.test(String(src))) {
      continue;
    }
    for (const [re, provider] of CHALLENGE_FRAMES) {
      if (re.test(String(src))) {
        return { kind: 'captcha', provider };
      }
    }
  }
  const marks = Array.isArray(signals.marks) ? signals.marks : [];
  return marks.length > 0 ? { kind: 'captcha', provider: String(marks[0]) } : undefined;
}

// fetchMain runs a browse task: it uses the session's Chromium, starting one
// when none is running, and prints the page as JSON. A failure prints its
// reason on stdout, which is what the task returns, and exits 1.
async function fetchMain(argv) {
  let chromium;
  let timer;
  let code = 0;
  try {
    const args = fetchArgs(argv);
    if (!(await waitFor(CDP_PORT, 2))) {
      chromium = launch(profileDir(), []);
      if (!(await waitFor(CDP_PORT, 30))) {
        throw new Error('Chromium did not answer on its DevTools port within 30 s');
      }
    }
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`gregale-browser fetch: ${args.url} did not load within ${args.timeout} s`)),
        args.timeout * 1000);
    });
    const page = await Promise.race([fetchPage(CDP_PORT, args), late]);
    process.stdout.write(JSON.stringify(page) + '\n');
  } catch (err) {
    console.log(err.message);
    code = 1;
  } finally {
    clearTimeout(timer);
  }
  if (chromium) {
    const exited = new Promise((r) => chromium.on('exit', r));
    chromium.kill('SIGTERM');
    await Promise.race([exited, new Promise((r) => setTimeout(r, 5000))]);
    chromium.kill('SIGKILL');
    rmSync(profileDir(), { recursive: true, force: true });
  }
  exitAfterFlush(code);
}

// ACT_KINDS are the actions act takes (ADR-20261117065818 §1); ACT_KEYS the
// keys press may press, with their CDP key event fields.
export const ACT_KINDS = ['navigate', 'click', 'type', 'type_secret', 'press', 'scroll', 'back', 'snapshot',
  'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp', 'drag', 'check',
  'click_at', 'move_to', 'drag_to', 'mouse_down', 'mouse_up', 'scroll_at', 'type_text', 'keys'];
// POINT_KINDS are a hosted run's pointer and keyboard actions by position
// (ADR-20261223230500 §2, screenshots). Points are the viewport's CSS
// pixels, which are its screenshot's.
const POINT_KINDS = new Set(['click_at', 'move_to', 'drag_to', 'mouse_down', 'mouse_up', 'scroll_at', 'type_text', 'keys']);
// KEYS_MAX and SCROLL_MAX are api.SandboxDesktopActionKeysMax and
// api.SandboxDesktopScrollMax; a wheel click scrolls WHEEL_PX pixels.
const KEYS_MAX = 16;
const SCROLL_MAX = 50;
const WHEEL_PX = 100;
// MCP_TOOLS are the Playwright MCP tools act mcp calls (ADR-20261202083459
// §4), as api.SandboxBrowserMCPTools lists them; vmmd checked their
// arguments.
export const MCP_TOOLS = ['browser_navigate', 'browser_snapshot', 'browser_click', 'browser_type', 'browser_press_key',
  'browser_select_option', 'browser_hover', 'browser_wait_for', 'browser_take_screenshot', 'browser_tabs', 'browser_file_upload',
  'browser_drag'];
// WAIT_FOR are the conditions wait takes (ADR-20261128180713 §3).
export const WAIT_FOR = ['text', 'ref_gone', 'url_contains', 'load', 'ms', 'selector', 'network_idle'];
// ADR-20261211201414: a selector is at most SELECTOR_MAX_CHARS characters
// (api.SandboxBrowserSelectorMaxChars), a click clicks at most CLICKS_MAX
// times (api.SandboxBrowserClickCountMax), a drag moves in DRAG_STEPS steps
// (api.SandboxBrowserDragSteps) and network_idle waits for NETWORK_IDLE_MS
// with no request in flight (api.SandboxBrowserNetworkIdleMS).
export const SELECTOR_MAX_CHARS = 500;
export const CLICKS_MAX = 3;
export const DRAG_STEPS = 10;
export const NETWORK_IDLE_MS = 500;
export const BUTTONS = ['left', 'middle', 'right'];
// TABS_MAX is the most tabs a session keeps; a page's popups past it are
// closed.
export const TABS_MAX = 10;
export const ACT_KEYS = {
  Enter: { key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: '\r' },
  Tab: { key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 },
  Escape: { key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 },
  Backspace: { key: 'Backspace', code: 'Backspace', windowsVirtualKeyCode: 8 },
  ArrowUp: { key: 'ArrowUp', code: 'ArrowUp', windowsVirtualKeyCode: 38 },
  ArrowDown: { key: 'ArrowDown', code: 'ArrowDown', windowsVirtualKeyCode: 40 },
  ArrowLeft: { key: 'ArrowLeft', code: 'ArrowLeft', windowsVirtualKeyCode: 37 },
  ArrowRight: { key: 'ArrowRight', code: 'ArrowRight', windowsVirtualKeyCode: 39 },
  PageUp: { key: 'PageUp', code: 'PageUp', windowsVirtualKeyCode: 33 },
  PageDown: { key: 'PageDown', code: 'PageDown', windowsVirtualKeyCode: 34 },
  Home: { key: 'Home', code: 'Home', windowsVirtualKeyCode: 36 },
  End: { key: 'End', code: 'End', windowsVirtualKeyCode: 35 },
};
const ACT_ELEMENTS_MAX = 150;

// CHORD_MODIFIERS are a chord's modifier keys with their CDP bits, and
// CHORD_KEYS its other named keys, lower case: the names
// images/sandbox-desktop's gregale-desktop takes, X keysyms included, so a
// model presses the same keys on a desktop and in a browser.
const CHORD_MODIFIERS = { alt: 1, option: 1, ctrl: 2, control: 2, ctl: 2, meta: 4, super: 4, cmd: 4, command: 4, win: 4, windows: 4, shift: 8 };
const CHORD_KEYS = {
  ...Object.fromEntries(Object.entries(ACT_KEYS).map(([name, k]) => [name.toLowerCase(), k])),
  return: ACT_KEYS.Enter, kp_enter: ACT_KEYS.Enter, esc: ACT_KEYS.Escape,
  up: ACT_KEYS.ArrowUp, down: ACT_KEYS.ArrowDown, left: ACT_KEYS.ArrowLeft, right: ACT_KEYS.ArrowRight,
  prior: ACT_KEYS.PageUp, page_up: ACT_KEYS.PageUp, next: ACT_KEYS.PageDown, page_down: ACT_KEYS.PageDown,
  delete: { key: 'Delete', code: 'Delete', windowsVirtualKeyCode: 46 },
  del: { key: 'Delete', code: 'Delete', windowsVirtualKeyCode: 46 },
  insert: { key: 'Insert', code: 'Insert', windowsVirtualKeyCode: 45 },
  space: { key: ' ', code: 'Space', windowsVirtualKeyCode: 32, text: ' ' },
  ...Object.fromEntries(Array.from({ length: 12 }, (_, i) => [`f${i + 1}`, { key: `F${i + 1}`, code: `F${i + 1}`, windowsVirtualKeyCode: 112 + i }])),
};
// CHORD_SIGNS are the keysym names of the signs a chord may name.
const CHORD_SIGNS = { plus: '+', minus: '-', equal: '=', comma: ',', period: '.', slash: '/', backslash: '\\', semicolon: ';', apostrophe: "'",
  grave: '`', bracketleft: '[', bracketright: ']', question: '?', underscore: '_', asterisk: '*', at: '@', numbersign: '#', percent: '%' };

// keyChord reads one key or chord, such as ctrl+a, as the CDP key event it
// is, its modifier bits in modifiers. It throws on a name it does not know.
export function keyChord(chord) {
  const parts = chord === '+' ? ['plus'] : String(chord).split('+');
  const name = parts.pop();
  let modifiers = 0;
  for (const m of parts) {
    if (!Object.hasOwn(CHORD_MODIFIERS, m.toLowerCase())) {
      throw new Error(`key ${JSON.stringify(chord)}: ${JSON.stringify(m)} is not a modifier key`);
    }
    modifiers |= CHORD_MODIFIERS[m.toLowerCase()];
  }
  const lower = name.toLowerCase();
  let k = Object.hasOwn(CHORD_KEYS, lower) ? { ...CHORD_KEYS[lower] } : null;
  const sign = Object.hasOwn(CHORD_SIGNS, lower) ? CHORD_SIGNS[lower] : name;
  if (!k && /^[\x21-\x7e]$/.test(sign)) {
    const c = modifiers & 8 ? sign.toUpperCase() : sign;
    const upper = c.toUpperCase();
    const code = /[A-Z]/.test(upper) ? `Key${upper}` : /[0-9]/.test(c) ? `Digit${c}` : '';
    k = { key: c, code, windowsVirtualKeyCode: code ? upper.charCodeAt(0) : 0, text: c };
  }
  if (!k) {
    throw new Error(`key ${JSON.stringify(chord)}: ${JSON.stringify(name)} is not a key the browser takes`);
  }
  if (modifiers & 7) {
    delete k.text; // a shortcut types nothing
  }
  return { ...k, modifiers };
}

// pointerFile keeps where the session's pointer is between actions, and
// whether mouse_down left its button pressed.
const pointerFile = () => join(stateDir(), 'pointer.json');
function readPointer() {
  try {
    const p = JSON.parse(readFileSync(pointerFile(), 'utf8'));
    return Number.isFinite(p.x) && Number.isFinite(p.y) ? { x: p.x, y: p.y, down: p.down === true } : null;
  } catch {
    return null;
  }
}
function writePointer(p) {
  mkdirSync(stateDir(), { recursive: true, mode: 0o700 });
  writeFileSync(pointerFile(), JSON.stringify(p), { mode: 0o600 });
}

// actArgs reads act's kind and flags. A value (navigate's URL, type's
// text) comes after --, so it is never a flag.
export function actArgs(argv) {
  const kind = argv[0];
  if (!ACT_KINDS.includes(kind)) {
    throw new Error(`gregale-browser act: kind must be one of ${ACT_KINDS.join(', ')}`);
  }
  const rest = argv.slice(1);
  const dash = rest.indexOf('--');
  const flags = dash >= 0 ? rest.slice(0, dash) : rest;
  const out = { kind, maxChars: 4000, timeout: 30, value: dash >= 0 ? rest[dash + 1] : undefined, submit: false };
  if (kind === 'select' || kind === 'upload' || kind === 'keys') {
    // Their values are every argument after --, each one value.
    out.values = dash >= 0 ? rest.slice(dash + 1) : [];
  }
  for (let i = 0; i < flags.length; i++) {
    const flag = flags[i];
    if (flag === '--submit') {
      out.submit = true;
      continue;
    }
    if (flag === '--code') {
      // type_secret's value is a one-time code.
      out.code = true;
      continue;
    }
    if (flag === '--full-page') {
      // ADR-20261208072512 §1: the screenshot is the whole page.
      out.fullPage = true;
      continue;
    }
    const raw = flags[++i];
    if (flag === '--for') {
      if (!WAIT_FOR.includes(raw)) {
        throw new Error(`gregale-browser act: --for must be one of ${WAIT_FOR.join(', ')}`);
      }
      out.waitFor = raw;
      continue;
    }
    if (flag === '--name') {
      if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(raw || '')) {
        throw new Error('gregale-browser act: --name must be a typed credential\'s name');
      }
      out.name = raw;
      continue;
    }
    if (flag === '--site') {
      if (!/^(\*\.)?[a-z0-9.-]{1,253}$/.test(raw || '')) {
        throw new Error('gregale-browser act: --site must be a host name');
      }
      (out.sites = out.sites || []).push(raw);
      continue;
    }
    if (flag === '--key') {
      if (!Object.hasOwn(ACT_KEYS, raw)) {
        throw new Error(`gregale-browser act: --key must be one of ${Object.keys(ACT_KEYS).join(', ')}`);
      }
      out.key = raw;
      continue;
    }
    if (flag === '--screenshot') {
      if (!/^\/workspace\/\.gregale-screenshot-[0-9a-f-]{36}\.jpg$/.test(raw || '')) {
        throw new Error('gregale-browser act: --screenshot must be /workspace/.gregale-screenshot-<uuid>.jpg');
      }
      out.screenshot = raw;
      continue;
    }
    if (flag === '--direction') {
      if (raw !== 'up' && raw !== 'down' && !(kind === 'scroll_at' && (raw === 'left' || raw === 'right'))) {
        throw new Error('gregale-browser act: --direction must be up or down, or left or right for scroll_at');
      }
      out.direction = raw;
      continue;
    }
    if (flag === '--at' || flag === '--to-at') {
      const m = /^(\d{1,5}),(\d{1,5})$/.exec(raw || '');
      if (!m || !POINT_KINDS.has(kind)) {
        throw new Error(`gregale-browser act: ${flag} is X,Y, for an action by position`);
      }
      out[flag === '--at' ? 'at' : 'toAt'] = { x: Number(m[1]), y: Number(m[2]) };
      continue;
    }
    if (flag === '--tool') {
      if (!MCP_TOOLS.includes(raw)) {
        throw new Error(`gregale-browser act: --tool must be one of ${MCP_TOOLS.join(', ')}`);
      }
      out.tool = raw;
      continue;
    }
    if (flag === '--dialog') {
      // ADR-20261206152828 §3: answer the tab's open dialog, or the first
      // one the action opens.
      if (raw !== 'accept' && raw !== 'dismiss') {
        throw new Error('gregale-browser act: --dialog must be accept or dismiss');
      }
      out.dialog = { accept: raw === 'accept' };
      continue;
    }
    if (flag === '--dialog-text-b64') {
      if (!/^[A-Za-z0-9+/]*={0,2}$/.test(raw || '')) {
        throw new Error('gregale-browser act: --dialog-text-b64 must be base64');
      }
      out.dialogText = Buffer.from(raw, 'base64').toString('utf8');
      if ([...out.dialogText].length > DIALOG_TEXT_MAX) {
        throw new Error(`gregale-browser act: a dialog answer's text is at most ${DIALOG_TEXT_MAX} characters`);
      }
      continue;
    }
    if (flag === '--selector-b64' || flag === '--to-selector-b64') {
      // ADR-20261211201414 §1, §3: a CSS selector, base64 so it never reads
      // as a flag.
      const v = /^[A-Za-z0-9+/]*={0,2}$/.test(raw || '') ? Buffer.from(raw, 'base64').toString('utf8') : '';
      if (v === '' || [...v].length > SELECTOR_MAX_CHARS || /[\u0000-\u001f\u007f]/.test(v)) {
        throw new Error(`gregale-browser act: ${flag} is a selector of 1 to ${SELECTOR_MAX_CHARS} printable characters, base64`);
      }
      out[flag === '--selector-b64' ? 'selector' : 'toSelector'] = v;
      continue;
    }
    if (flag === '--button') {
      if (!BUTTONS.includes(raw)) {
        throw new Error(`gregale-browser act: --button must be one of ${BUTTONS.join(', ')}`);
      }
      out.button = raw;
      continue;
    }
    if (flag === '--checked') {
      if (raw !== 'true' && raw !== 'false') {
        throw new Error('gregale-browser act: --checked must be true or false');
      }
      out.checked = raw === 'true';
      continue;
    }
    if (flag === '--action-id') {
      // The action's ID, for the session recording's timeline only.
      if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(raw)) {
        throw new Error('gregale-browser act: --action-id must be a UUID');
      }
      out.actionId = raw;
      continue;
    }
    const value = Number(raw);
    if (!Number.isInteger(value) || value < 1) {
      throw new Error(`gregale-browser act: ${flag} needs a positive integer`);
    }
    if (flag === '--ref') {
      out.ref = value;
    } else if (flag === '--max-chars') {
      out.maxChars = value;
    } else if (flag === '--timeout') {
      out.timeout = value;
    } else if (flag === '--ms') {
      out.ms = value;
    } else if (flag === '--tab') {
      out.tab = value;
    } else if (flag === '--clicks') {
      if (value > CLICKS_MAX) {
        throw new Error(`gregale-browser act: --clicks is 1 to ${CLICKS_MAX}`);
      }
      out.clicks = value;
    } else if (flag === '--to-ref') {
      out.toRef = value;
    } else if (flag === '--amount') {
      if (value > SCROLL_MAX || kind !== 'scroll_at') {
        throw new Error(`gregale-browser act: --amount is 1 to ${SCROLL_MAX} wheel clicks, for scroll_at`);
      }
      out.amount = value;
    } else {
      throw new Error(`gregale-browser act: unknown flag ${flag}`);
    }
  }
  const url = () => out.value && /^https?:\/\//i.test(out.value);
  // target: the element is a snapshot ref or a selector, never both
  // (ADR-20261211201414 §1).
  const target = () => !!(out.ref || out.selector) && !(out.ref && out.selector);
  const need = {
    navigate: url,
    click: target,
    type: () => target() && out.value !== undefined,
    type_secret: () => target() && out.value === undefined && out.name && out.sites,
    press: () => out.key,
    scroll: () => out.direction,
    back: () => true,
    snapshot: () => true,
    select: () => target() && out.values.length > 0,
    hover: target,
    drag: () => target() && !!(out.toRef || out.toSelector) && !(out.toRef && out.toSelector),
    check: () => target() && out.checked !== undefined,
    wait: () => {
      switch (out.waitFor) {
        case 'text':
        case 'url_contains':
          return out.value !== undefined && out.value !== '';
        case 'ref_gone':
          return out.ref;
        case 'ms':
          return out.ms && out.ms <= out.timeout * 1000;
        case 'load':
        case 'network_idle':
          return true;
        case 'selector':
          return !!out.selector;
        default:
          return false;
      }
    },
    upload: () => target() && out.values.length > 0 && out.values.every(uploadPath),
    tab_open: url,
    tab_switch: () => out.tab,
    tab_close: () => out.tab,
    click_at: () => out.at,
    move_to: () => out.at,
    drag_to: () => out.at && out.toAt,
    mouse_down: () => true,
    mouse_up: () => true,
    scroll_at: () => out.direction,
    type_text: () => out.value,
    keys: () => out.values.length > 0 && out.values.length <= KEYS_MAX && out.values.every(keyChord),
    mcp: () => {
      if (!out.tool) {
        return false;
      }
      try {
        out.arguments = JSON.parse(out.value ?? '{}');
      } catch {
        return false;
      }
      return out.arguments !== null && typeof out.arguments === 'object' && !Array.isArray(out.arguments);
    },
  };
  if (out.dialogText !== undefined) {
    if (!out.dialog || !out.dialog.accept) {
      throw new Error('gregale-browser act: --dialog-text-b64 goes with --dialog accept');
    }
    out.dialog.text = out.dialogText;
  }
  delete out.dialogText;
  if (out.fullPage && (!out.screenshot || kind === 'mcp')) {
    throw new Error('gregale-browser act: --full-page goes with --screenshot, on a kind other than mcp');
  }
  if ((out.button || out.clicks) && kind !== 'click' && kind !== 'click_at') {
    throw new Error('gregale-browser act: --button and --clicks go with click and click_at');
  }
  if ((out.toRef || out.toSelector) && kind !== 'drag') {
    throw new Error('gregale-browser act: --to-ref and --to-selector-b64 go with drag');
  }
  if ((out.name || out.sites || out.code) && kind !== 'type_secret') {
    throw new Error('gregale-browser act: --name, --site and --code go with type_secret');
  }
  if (out.checked !== undefined && kind !== 'check') {
    throw new Error('gregale-browser act: --checked goes with check');
  }
  if (out.selector && !['click', 'hover', 'type', 'type_secret', 'select', 'upload', 'drag', 'check'].includes(kind) &&
    !(kind === 'wait' && out.waitFor === 'selector')) {
    throw new Error('gregale-browser act: --selector-b64 goes with an element action or a wait for selector');
  }
  if (out.dialog && kind === 'mcp') {
    throw new Error("gregale-browser act mcp: takes no --dialog; the session's dialog policy answers its dialogs");
  }
  if (!need[kind]()) {
    throw new Error(`gregale-browser act ${kind}: missing its argument (navigate, tab_open: -- <url>; click, hover: --ref or ` +
      '--selector-b64; type: a target and -- <text>; type_secret: a target, --name and --site; select: a target and -- <values>; upload: a target and -- <paths under ' +
      '/workspace>; drag: a target and --to-ref or --to-selector-b64; check: a target and --checked; press: --key; ' +
      'scroll: --direction; click_at, move_to: --at; drag_to: --at and --to-at; scroll_at: --direction; type_text: -- <text>; ' +
      'keys: -- <keys>; wait: --for and its value; tab_switch, tab_close: --tab; mcp: --tool and -- <JSON object>)');
  }
  return out;
}

// exitAfterFlush exits with code once stdout has handed the OS everything
// written to it. process.exit drops what a pipe has not taken yet, so an
// answer over the 64 KiB pipe buffer (a network page, a response body, an
// extract page) reached vmmd cut short and apid dropped it as not JSON.
export function exitAfterFlush(code) {
  process.stdout.write('', () => process.exit(code));
}

// uploadPath reports whether p is a file upload may hand a page: a clean
// path under /workspace, as vmmd validated it.
export function uploadPath(p) {
  return typeof p === 'string' && p.startsWith('/workspace/') && !p.split('/').some((s) => s === '..' || s === '.') &&
    !p.includes('//') && !p.endsWith('/') && !/[\0\r\n]/.test(p);
}

// SNAPSHOT is the page script that stamps refs on the visible interactive
// elements and reads them with the page's text. Its arguments are numbers
// act validated; nothing a caller typed is evaluated.
export function snapshotScript(maxChars, limit = ACT_ELEMENTS_MAX, start = 1) {
  return `(() => {
  const maxChars = ${Number(maxChars)}, limit = ${Number(limit)}, start = ${Number(start)};
  // A hosted checkout's card fields keep their values (ADR-20261128180713 §4).
  const payHosts = ${PAYMENT_HOSTS()};
  const payHost = (h) => payHosts.some((n) => h === n || h.endsWith('.' + n));
  // The page and its rendered same-origin iframes, to FRAME_DEPTH: refs are
  // stamped in each, and a frame's text follows the page's under its URL.
  const docs = [];
  const visit = (doc, depth) => {
    docs.push(doc);
    if (depth >= ${FRAME_DEPTH}) return;
    for (const f of doc.querySelectorAll('iframe,frame')) {
      let inner = null;
      try { inner = f.contentDocument; } catch (e) { inner = null; }
      const box = f.getBoundingClientRect();
      if (inner && box.width > 0 && box.height > 0) visit(inner, depth + 1);
    }
  };
  visit(document, 0);
  for (const doc of docs) for (const el of doc.querySelectorAll('[data-gregale-ref]')) el.removeAttribute('data-gregale-ref');
  const sel = 'a[href],button,input:not([type=hidden]),select,textarea,summary,[contenteditable=""],[contenteditable=true],' +
    '[role=button],[role=link],[role=checkbox],[role=radio],[role=tab],[role=menuitem],[role=option],[role=switch],' +
    '[role=textbox],[role=combobox],[role=searchbox]';
  const clean = (v) => String(v || '').replace(/\\s+/g, ' ').trim().slice(0, 100);
  const roleOf = (el) => {
    const tag = el.tagName.toLowerCase();
    if (tag === 'a') return 'link';
    if (tag === 'select') return 'combobox';
    if (tag === 'textarea') return 'textbox';
    if (tag === 'input') {
      const t = (el.getAttribute('type') || 'text').toLowerCase();
      if (t === 'checkbox' || t === 'radio') return t;
      if (t === 'submit' || t === 'button' || t === 'reset' || t === 'image') return 'button';
      return t === 'search' ? 'searchbox' : 'textbox';
    }
    if (el.isContentEditable) return 'textbox';
    return tag === 'summary' ? 'button' : tag;
  };
  const elements = [];
  let more = false;
  for (const el of docs.flatMap((doc) => Array.from(doc.querySelectorAll(sel)))) {
    const box = el.getBoundingClientRect();
    const style = el.ownerDocument.defaultView.getComputedStyle(el);
    if (box.width === 0 || box.height === 0 || style.visibility === 'hidden' || style.display === 'none' || el.disabled) continue;
    if (elements.length >= limit) { more = true; break; }
    const ref = start + elements.length;
    el.setAttribute('data-gregale-ref', String(ref));
    const role = el.getAttribute('role') || roleOf(el);
    const label = el.labels && el.labels[0] ? el.labels[0].innerText : '';
    const name = clean(el.getAttribute('aria-label') || label || el.getAttribute('placeholder') || el.innerText ||
      (el.type === 'submit' || el.type === 'button' ? el.value : '') || el.getAttribute('title') || el.getAttribute('alt'));
    const e = { ref, role, name };
    if ((role === 'textbox' || role === 'searchbox' || role === 'combobox') && el.type !== 'password' && 'value' in el &&
      !(payHost(el.ownerDocument.location.hostname) && ${CARD_FIELD}(el))) {
      e.value = el.hasAttribute('data-gregale-secret') && el.value ? '[redacted]' : clean(el.value);
    }
    if (role === 'checkbox' || role === 'radio') e.checked = !!el.checked;
    elements.push(e);
  }
  let page = document.body ? document.body.innerText : '';
  for (const doc of docs.slice(1)) {
    const text = doc.body ? doc.body.innerText.trim() : '';
    if (text) page += '\\n\\n[frame ' + doc.location.href + ']\\n' + text;
  }
  const all = Array.from(page);
  return { url: location.href, title: document.title.slice(0, 1024), elements, more_elements: more,
    text: all.slice(0, maxChars).join(''), truncated: all.length > maxChars };
})()`;
}

// FRAME_DEPTH is how deep a snapshot and a ref's lookup go into same-origin
// iframes: a page's iframe, its iframes, and theirs.
export const FRAME_DEPTH = 3;

// FRAME_FIND is a page function that finds a query's element in the page or
// in a same-origin iframe of it (a cross-origin one throws on contentDocument
// and is skipped), and answers it with the offset of its frame's viewport in
// the page's, so a point inside a frame is in the page's coordinates.
export const FRAME_FIND = `((q) => {
  const walk = (doc, dx, dy, depth) => {
    const el = doc.querySelector(q);
    if (el) return { el, dx, dy };
    if (depth >= ${FRAME_DEPTH}) return null;
    for (const f of doc.querySelectorAll('iframe,frame')) {
      let inner = null;
      try { inner = f.contentDocument; } catch (e) { inner = null; }
      if (!inner) continue;
      const b = f.getBoundingClientRect();
      const cs = f.ownerDocument.defaultView.getComputedStyle(f);
      const r = walk(inner, dx + b.left + f.clientLeft + (parseFloat(cs.paddingLeft) || 0),
        dy + b.top + f.clientTop + (parseFloat(cs.paddingTop) || 0), depth + 1);
      if (r) return r;
    }
    return null;
  };
  return walk(document, 0, 0, 0);
})`;

// refQuery is the CSS query for a ref's element.
export function refQuery(ref) {
  return `[data-gregale-ref="${Number(ref)}"]`;
}

// refScript finds a ref's element, scrolls it into view and returns its
// centre, or null when the ref is not on the page.
export function refScript(ref) {
  return pointScript(refQuery(ref));
}

// CROSS_FRAMES_MAX is how many cross-origin frames a snapshot and an
// action reach (ADR-20261128180713 §4).
export const CROSS_FRAMES_MAX = 16;

// PAYMENT_FRAME_SITES are payment providers' card-entry hosts: agents read
// their frames but do not type into them unless the session allows payment
// frames (ADR-20261128180713 §4). A name matches itself, *.name every name
// below it.
export const PAYMENT_FRAME_SITES = ['*.stripe.com', '*.stripe.network', '*.adyen.com', '*.adyenpayments.com',
  '*.braintreegateway.com', '*.braintree-api.com', '*.paypal.com', '*.paypalobjects.com', '*.checkout.com',
  '*.squareup.com', '*.squarecdn.com', '*.authorize.net', '*.recurly.com', '*.mollie.com', '*.klarna.com',
  '*.worldpay.com', '*.globalpay.com', '*.cybersource.com', '*.chargebee.com', '*.paddle.com', '*.razorpay.com'];

// paymentFrame is the payment provider's host a frame's URL is on, or ''.
export function paymentFrame(url) {
  let host;
  try {
    host = new URL(url).hostname.toLowerCase().replace(/\.$/, '');
  } catch {
    return '';
  }
  for (const site of PAYMENT_FRAME_SITES) {
    const name = site.slice(2);
    if (host === name || host.endsWith('.' + name)) {
      return host;
    }
  }
  return '';
}

// PAYMENT_HOSTS is PAYMENT_FRAME_SITES' names, for page scripts.
const PAYMENT_HOSTS = () => JSON.stringify(PAYMENT_FRAME_SITES.map((site) => site.slice(2)));

// CARD_FIELD is a page function: whether a form field takes card details,
// by its autocomplete token (cc-*) or its name, id, label or placeholder.
// On a page on a payment provider's host (a hosted checkout) agents read
// such fields but do not type into them, and their values never reach the
// agent (ADR-20261128180713 §4).
export const CARD_FIELD = `((el) => {
  if (!el || !el.getAttribute) return false;
  if (/(^|\\s)cc-/i.test(el.getAttribute('autocomplete') || '')) return true;
  const words = [el.getAttribute('name'), el.id, el.getAttribute('aria-label'), el.getAttribute('placeholder'),
    el.labels && el.labels[0] ? el.labels[0].innerText : ''].join(' ');
  return /card.?(num|no\\b|code)|card number|cc.?(num|exp|csc|cvc|cvv)|cvc|cvv|csc|security.?code|expir|exp.?(date|month|year|mm|yy|mo\\b|yr\\b)|mm ?\\/ ?yy|(^|[^a-z])pan([^a-z]|$)/i
    .test(words);
})`;

// cardFieldScript answers the host of the page a query's element is on when
// the element is a card field, else ''.
export function cardFieldScript(q) {
  return `(() => { const r = ${FRAME_FIND}('${q}'); if (!r || !${CARD_FIELD}(r.el)) return '';
  return r.el.ownerDocument.location.hostname; })()`;
}

// CARD_FIELDS_PRESENT answers whether the page has a card field: in its
// document, its same-origin iframes or their open shadow roots.
export const CARD_FIELDS_PRESENT = `(() => {
  const roots = [document];
  for (let i = 0; i < roots.length && i < 500; i++) {
    const root = roots[i];
    for (const el of root.querySelectorAll('*')) {
      if (/^(INPUT|SELECT|TEXTAREA)$/.test(el.tagName) && ${CARD_FIELD}(el)) return true;
      if (el.shadowRoot) roots.push(el.shadowRoot);
      if (/^I?FRAME$/.test(el.tagName)) { try { if (el.contentDocument) roots.push(el.contentDocument); } catch (e) {} }
    }
  }
  return false;
})()`;

// CARD_FIELD_FOCUSED answers whether the focused element is a card field,
// followed into same-origin iframes and open shadow roots.
export const CARD_FIELD_FOCUSED = `(() => {
  let el = document.activeElement;
  for (let i = 0; el && i < 20; i++) {
    let inner = null;
    if (el.shadowRoot && el.shadowRoot.activeElement) inner = el.shadowRoot.activeElement;
    else if (/^I?FRAME$/.test(el.tagName)) { try { inner = el.contentDocument && el.contentDocument.activeElement; } catch (e) { inner = null; } }
    if (!inner || inner === el) break;
    el = inner;
  }
  return ${CARD_FIELD}(el);
})()`;

// redactPaymentSnapshot blanks field values in a Playwright MCP snapshot
// that may be card details (ADR-20261128180713 §4): with all, every
// field's; with frames (a payment frame on a tab), every field's in a
// cross-origin frame (refs f<N>e<M>); with page (a tab on a payment
// provider's host), every field's, since a snapshot's labels may be in any
// language. A field's value follows its key on the line, or is its
// "- text:" child, and a list's choice is its "[selected]" option.
export function redactPaymentSnapshot(text, { frames = false, page = false, all = false } = {}) {
  if ((!frames && !page && !all) || typeof text !== 'string') {
    return text;
  }
  const field = /^(\s*)- '?(?:textbox|combobox|searchbox|spinbutton|listbox)\b(.*?)\[ref=(f\d+)?e\d+\]/;
  let child = null;
  return text.split('\n').map((line) => {
    if (child !== null) {
      const indent = line.match(/^\s*/)[0];
      if (line.trim() && indent.length > child.length) {
        if (/^\s*- text: /.test(line)) {
          return indent + '- text: [redacted]';
        }
        if (/^\s*- '?option\b.*\[selected\]/.test(line)) {
          return indent + '- option "[redacted]" [selected]';
        }
        return line;
      }
      child = null;
    }
    const m = line.match(field);
    if (!m || !(all || page || (frames && m[3]))) {
      return line;
    }
    const rest = line.slice(m[0].length);
    const colon = rest.search(/'?:( |$)/);
    if (colon < 0) {
      return line;
    }
    const sep = rest.slice(colon).match(/^'?:/)[0];
    if (rest.slice(colon + sep.length).trim() === '') {
      child = m[1];
      return line;
    }
    return m[0] + rest.slice(0, colon) + sep + ' [redacted]';
  }).join('\n');
}

// paymentFramesSetting is start's GREGALE_BROWSER_PAYMENT_FRAMES=1, which
// vmmd puts in its command for a session created with allow_payment_frames
// (ADR-20261128180713 §4).
export function paymentFramesSetting(env = process.env) {
  return env.GREGALE_BROWSER_PAYMENT_FRAMES === '1';
}

// sessionPaymentFrames asks start whether the session's agents may type
// into payment frames; act runs apart from start and has none of its
// environment. No answer is no.
export async function sessionPaymentFrames(socket = captureSocket()) {
  try {
    return (await captureRead('/settings', socket)).payment_frames === true;
  } catch {
    return false;
  }
}

// cardScript runs in a frame that takes card details, in a world of its
// own. It draws the values of the frame's fields as dots with a stylesheet
// in the document and each shadow root (closed holds the closed ones), so a
// field the page adds or draws again is covered from the start; the form,
// its labels and placeholders stay as they are. all covers every field that
// holds text, else CARD_FIELD's only, by marking the others plain. owner is
// whose dots they are: a recording's stay on under a screenshot's.
//
// 'cover' puts them on, waits until the page has drawn them, and answers
// whether a field was not covered before. A hidden frame, or one out of
// view, draws nothing, so it does not wait for long; when such a frame comes
// into view Chromium first shows its last drawing, without the dots. So
// 'check' answers {covered, cards, drawn, hidden}: whether every card field
// is covered by owner, whether there are any, when the dots were drawn (Unix
// milliseconds, 0 for not yet), and whether the tab is in the background.
// 'uncover' takes them off.
export const cardScript = `function (op, owner, all, ...closed) {
  const PLAIN = 'data-gregale-plain', NAME = '--gregale-cards', DRAWN = '--gregale-drawn';
  const other = /^(button|submit|reset|checkbox|radio|hidden|image|range|color|file)$/i;
  const card = ${CARD_FIELD};
  const text = (el) => el.tagName === 'INPUT' ? !other.test(el.type) : /^(SELECT|TEXTAREA)$/.test(el.tagName) ||
    (el.hasAttribute('contenteditable') && el.isContentEditable);
  const roots = new Set([document, ...closed]);
  const fields = [];
  for (const root of roots) {
    for (const el of root.querySelectorAll('*')) {
      if (el.shadowRoot) roots.add(el.shadowRoot);
      if (text(el)) fields.push({ el, root, plain: !all && !card(el) });
    }
  }
  const name = (sheet) => { try { return sheet.cssRules[0].style.getPropertyValue(NAME).trim(); } catch (e) { return ''; } };
  const own = (root) => [...root.adoptedStyleSheets].find((s) => name(s) === owner);
  const has = (root) => !!own(root);
  const drawn = () => Number(own(document)?.cssRules[0].style.getPropertyValue(DRAWN)) || 0;
  const wait = (ms) => new Promise((done) => {
    const end = Date.now() + ms;
    const poll = () => (drawn() || Date.now() >= end ? done(changed) : setTimeout(poll, 10));
    poll();
  });
  const off = () => {
    let left = false;
    for (const root of roots) {
      if (has(root)) root.adoptedStyleSheets = [...root.adoptedStyleSheets].filter((s) => name(s) !== owner);
      left = left || [...root.adoptedStyleSheets].some((s) => name(s) !== '');
    }
    if (!left) for (const root of roots) for (const el of root.querySelectorAll('[' + PLAIN + ']')) el.removeAttribute(PLAIN);
  };
  if (op === 'uncover') { off(); return true; }
  if (op === 'check') {
    const cards = fields.filter((f) => !f.plain);
    return { cards: cards.length > 0, drawn: drawn(), hidden: document.hidden,
      covered: cards.every((f) => has(f.root) && !f.el.hasAttribute(PLAIN) && getComputedStyle(f.el).webkitTextSecurity !== 'none') };
  }
  let changed = false;
  for (const f of fields) {
    if (f.plain) f.el.setAttribute(PLAIN, '');
    else if (f.el.hasAttribute(PLAIN)) { f.el.removeAttribute(PLAIN); changed = true; }
    if (!f.plain && !has(f.root)) changed = true;
  }
  for (const root of roots) {
    if (has(root)) continue;
    const sheet = new CSSStyleSheet();
    sheet.replaceSync(['input', 'select', 'textarea', '[contenteditable]'].map((q) => q + ':not([' + PLAIN + '])').join(',') +
      '{' + NAME + ':' + owner + ';-webkit-text-security:disc!important}');
    root.adoptedStyleSheets = [...root.adoptedStyleSheets, sheet];
  }
  // A screenshot's go by themselves should its action die.
  if (owner !== 'record') setTimeout(off, 60000);
  if (!fields.some((f) => !f.plain)) return changed;
  if (changed || !drawn()) {
    const rule = own(document).cssRules[0].style;
    rule.removeProperty(DRAWN);
    requestAnimationFrame(() => requestAnimationFrame(() => rule.setProperty(DRAWN, String(Date.now()))));
  }
  return document.hidden ? changed : wait(1000);
}`;

let cardMasks = 0;

// How long drawn dots have to reach the screen: for a screenshot, whose
// capture draws the page again itself, and for a recording's screencast.
const CARD_SHOT_SETTLE_MS = 150;
const CARD_RECORD_SETTLE_MS = 1_000;

// cardMask covers the card details of the tab cdp is on while pictures of it
// are taken (ADR-20261128180713 §4): the fields whose values snapshots leave
// out. frames is the connection's one frameIndex.
//
// cover answers true once all are covered, false when they cannot be, and
// null when the page did not answer in ms. check answers the same, without
// changing the page, for a picture taken at a time: covered now, and drawn so
// by then, with settle milliseconds for the drawing to reach the screen on a
// busy machine. Card details not drawn with dots yet must be out of the
// picture: 'view' is of the viewport, 'page' of the whole page, and 'print'
// is drawn anew whatever was on the screen. A picture is kept only when both
// say true, before and after it.
export function cardMask(cdp, frames = frameIndex(cdp), owner = `shot-${process.pid}-${++cardMasks}`) {
  const touched = new Map();
  let pass = 0;
  const run = async (f, op) => {
    const closed = [];
    for (const backendNodeId of f.closed) {
      closed.push({ objectId: (await cdp.send('DOM.resolveNode', { backendNodeId, executionContextId: f.contextId }, f.session)).object.objectId });
    }
    const { result, exceptionDetails } = await cdp.send('Runtime.callFunctionOn', { functionDeclaration: cardScript, executionContextId: f.contextId,
      arguments: [op, owner, f.all].map((value) => ({ value })).concat(closed), returnByValue: true, awaitPromise: true }, f.session);
    if (exceptionDetails) {
      throw new Error('card details could not be covered');
    }
    return result.value;
  };
  // within answers work's result, false when it fails, null after ms.
  const within = (work, ms) => {
    let timer;
    return Promise.race([work.catch(() => false), new Promise((r) => {
      timer = setTimeout(() => r(null), ms);
    })]).finally(() => clearTimeout(timer));
  };
  const off = () => Promise.all([...touched.values()].map((f) => run(f, 'uncover').catch(() => {})));
  const mask = {
    // found: the last cover met card details; changed: it covered a field
    // that was not.
    found: false,
    changed: false,
    async cover(ms = 5_000) {
      const mine = ++pass;
      const once = async () => {
        const list = await frames.payments();
        const answers = await Promise.all(list.map((f) => {
          if (mine !== pass) {
            return false;
          }
          touched.set(f.contextId + ':' + (f.session || ''), f);
          return run(f, 'cover');
        }));
        mask.found = list.length > 0;
        mask.changed = mask.changed || answers.includes(true);
        return true;
      };
      mask.changed = false;
      // A frame that goes away or loads while it is read fails a pass; the
      // next one sees the page after it.
      const out = await within(once().catch(async () => {
        await new Promise((r) => setTimeout(r, 100));
        return mine === pass ? once() : false;
      }), ms);
      if (out === null && mine === pass) {
        pass++; // whatever is left of it runs no more
      }
      return out;
    },
    check: (at, ms = 5_000, { picture = 'view', settle = CARD_SHOT_SETTLE_MS } = {}) => within((async () => {
      const list = await frames.payments();
      const kept = await Promise.all(list.map(async (f) => {
        // Asked at once: a slow frame may be gone from view when it answers.
        const seen = picture === 'print' ? null : frames.inView(f.frameId, picture === 'page').catch(() => null);
        const r = await run(f, 'check');
        if (!r.covered) {
          return false;
        }
        if (!r.cards || r.hidden || picture === 'print') {
          return true;
        }
        return r.drawn ? r.drawn + settle <= at : (await seen) === false;
      }));
      return kept.every(Boolean);
    })(), ms),
    // draw has the frames of a whole-page picture that have not drawn their
    // dots do so: Chromium captures a frame out of view as it last drew it.
    // Each is scrolled into view, and the page back to where it was.
    draw: (ms = 5_000) => within((async () => {
      let from = null;
      for (const f of await frames.payments()) {
        const r = await run(f, 'check');
        if (!r.cards || r.drawn || r.hidden || (await frames.inView(f.frameId, true)) === false) {
          continue;
        }
        from = from || (await evalIn(cdp, null, '({ x: scrollX, y: scrollY })'));
        await frames.showFrame(f.frameId);
        for (const end = Date.now() + 1_000; Date.now() < end && !(await run(f, 'check')).drawn;) {
          await new Promise((done) => setTimeout(done, 20));
        }
      }
      if (from) {
        await evalIn(cdp, null, `scrollTo({ left: ${Number(from.x)}, top: ${Number(from.y)}, behavior: 'instant' })`);
      }
      return true;
    })(), ms),
    // uncover takes off what cover put on. A frame that is busy runs it
    // after the cover it was sent before, so no dots stay behind.
    async uncover(ms = 1_000) {
      pass++;
      const work = off();
      touched.clear();
      await within(work, ms);
    },
    // uncoverAll takes off owner's dots whoever put them on, and answers
    // whether it could.
    async uncoverAll(ms = 5_000) {
      pass++;
      touched.clear();
      return (await within((async () => {
        await Promise.all((await frames.payments()).map((f) => run(f, 'uncover')));
        return true;
      })(), ms)) === true;
    },
  };
  return mask;
}

// captureCovered runs capture with the card details of masks' tabs covered
// and answers what it did, or null when they were not covered before and
// after it; it tries three times, until a time that leaves the action its
// answer. The dots stay on in between: a frame a full-page capture brought
// into view has drawn them by the next one.
// With several tabs, one that does not answer at all (a dialog is open, its
// script is busy) cannot be captured either, and does not count.
export async function captureCovered(masks, capture, until, picture = 'view') {
  const ms = () => Math.max(0, Math.min(5_000, (until - Date.now()) / 3));
  const alone = masks.length === 1;
  const each = () => (alone ? ms() : Math.min(2_000, ms()));
  try {
    for (let i = 0; i < 3 && ms() > 0; i++) {
      const before = await Promise.all(masks.map((m) => m.cover(each())));
      if (!before.every((b) => b || (b === null && !alone))) {
        continue;
      }
      if (picture === 'page') {
        await Promise.all(masks.filter((m) => m.found).map((m) => m.draw(each())));
      }
      if (picture !== 'print' && masks.some((m) => m.found)) {
        await new Promise((r) => setTimeout(r, CARD_SHOT_SETTLE_MS + 10));
      }
      const at = Date.now();
      const out = await capture();
      const after = await Promise.all(masks.map((m) => m.check(at, each(), { picture })));
      if (after.every((a, n) => a || (a === null && !alone && (before[n] === null || !masks[n].found)))) {
        return out;
      }
    }
  } finally {
    await Promise.all(masks.map((m) => m.uncover()));
  }
  return null;
}

// PAYMENT_TYPING_TOOLS are the Playwright MCP tools that put text or a
// choice into a page (ADR-20261128180713 §4).
const PAYMENT_TYPING_TOOLS = new Set(['browser_type', 'browser_select_option', 'browser_press_key']);

// focusedPayment is where the tab's focus is when a key or text would reach
// a payment provider: in one of its frames, or in a card field on its own
// page; null anywhere else (ADR-20261128180713 §4).
async function focusedPayment(cdp, frames = frameIndex(cdp)) {
  const pageHost = paymentFrame(await evalIn(cdp, null, 'location.href').catch(() => ''));
  // On a provider's host a check that cannot run counts as a card field.
  if (pageHost && await evalIn(cdp, null, CARD_FIELD_FOCUSED).catch(() => true)) {
    return { what: 'card field', host: pageHost };
  }
  for (const f of (await frames.list().catch(() => [])).filter((x) => paymentFrame(x.url))) {
    if (await evalIn(cdp, f, 'document.hasFocus()').catch(() => true)) {
      return { what: 'payment frame', host: paymentFrame(f.url) };
    }
  }
  return null;
}

// mcpPaymentProblem is why an MCP typing tool is refused on the tab, or ''
// when it may go ahead (ADR-20261128180713 §4). With a payment provider's
// frame on the tab, its target may not be in a frame: a frame ref
// (f<N>e<M>), or a selector, which can enter frames; a key may not go to a
// focused payment frame. On a page on a provider's host (a hosted
// checkout) that has card fields, typing and choosing are refused, since a
// Playwright ref cannot be checked here, and a key may not go to a focused
// card field.
export async function mcpPaymentProblem(cdp, tool, toolArgs) {
  if (!PAYMENT_TYPING_TOOLS.has(tool)) {
    return '';
  }
  const refused = (where, host) => `${tool} ${where} on ${host}; agents do not type into payment providers' frames or card ` +
    'fields unless the session allows them (allow_payment_frames); a person can fill it in the live view';
  if (tool === 'browser_press_key') {
    const focused = await focusedPayment(cdp);
    return focused ? refused(`goes to a ${focused.what}`, focused.host) : '';
  }
  const pageHost = paymentFrame(await evalIn(cdp, null, 'location.href').catch(() => ''));
  // On a provider's host a check that cannot run counts as a card field.
  if (pageHost && await evalIn(cdp, null, CARD_FIELDS_PRESENT).catch(() => true)) {
    return refused('targets a page with card fields', pageHost);
  }
  const pay = (await frameIndex(cdp).list().catch(() => [])).filter((f) => paymentFrame(f.url));
  if (!pay.length) {
    return '';
  }
  // Playwright 0.0.83 names the element target; ref and selector are other
  // builds'. Every one given must be a page ref.
  const named = ['target', 'ref', 'selector', 'element_ref'].map((k) => toolArgs?.[k]).filter((v) => v !== undefined && v !== null);
  if (named.some((v) => typeof v !== 'string' || !/^e\d+$/.test(v))) {
    return refused('targets a frame or selector on a page with a payment frame', paymentFrame(pay[0].url));
  }
  return '';
}

// mcpPaymentContext is what redactPaymentSnapshot blanks, over every tab
// (Playwright's selected tab is not known here). A tab that cannot be read
// blanks every field: card details fail closed.
async function mcpPaymentContext(port) {
  const pages = await pageTargets(port).catch(() => null);
  if (!pages) {
    return { all: true };
  }
  const out = { frames: false, page: false, all: false };
  for (const page of pages.slice(0, 16)) {
    if (paymentFrame(page.url || '')) {
      out.page = true;
    }
    const ws = await connect(page).catch(() => null);
    if (!ws) {
      return { all: true };
    }
    try {
      const cdp = cdpSession(ws);
      if (paymentFrame(await evalIn(cdp, null, 'location.href').catch(() => page.url || ''))) {
        out.page = true;
      }
      const list = await frameIndex(cdp).list().catch(() => null);
      if (!list) {
        return { all: true };
      }
      if (list.some((f) => paymentFrame(f.url))) {
        out.frames = true;
      }
    } finally {
      ws.close();
    }
  }
  return out;
}

// mcpCoveredCall runs a Playwright MCP screenshot with the card details on
// every tab covered (which one it takes is not known here), or answers null
// when they could not be.
export async function mcpCoveredCall(port, call, deadline = Date.now() + 30_000, picture = 'view') {
  const sockets = [];
  try {
    const masks = [];
    for (const page of await pageTargets(port)) {
      const ws = await connect(page).catch(() => null);
      if (ws) {
        sockets.push(ws);
        masks.push(cardMask(cdpSession(ws)));
      } else if ((await pageTargets(port)).some((p) => p.id === page.id)) {
        return null;
      }
    }
    return await captureCovered(masks, call, deadline - 1_000, picture);
  } finally {
    sockets.forEach((ws) => ws.close());
  }
}

// CLEAR_REFS removes a snapshot's refs from a document and its rendered
// same-origin iframes, to FRAME_DEPTH.
const CLEAR_REFS = `(() => {
  const visit = (doc, depth) => {
    for (const el of doc.querySelectorAll('[data-gregale-ref]')) el.removeAttribute('data-gregale-ref');
    if (depth >= ${FRAME_DEPTH}) return;
    for (const f of doc.querySelectorAll('iframe,frame')) {
      let inner = null;
      try { inner = f.contentDocument; } catch (e) { inner = null; }
      if (inner) visit(inner, depth + 1);
    }
  };
  visit(document, 0);
  return true;
})()`;

// crossRoot reports whether a frame is one its parent's scripts cannot
// reach: its origin is not its parent's, or either is opaque.
export function crossRoot(origin, parentOrigin) {
  return !origin || !parentOrigin || origin === 'null' || parentOrigin === 'null' || origin !== parentOrigin;
}

// FRAME_IN_VIEW runs on a frame's owner element. An observer's own root is
// the tab's viewport, through every frame and scroller in between; one in a
// document that is not drawn itself never answers.
const FRAME_IN_VIEW = `function (page) {
  const box = this.getBoundingClientRect(), view = this.ownerDocument.defaultView;
  if (!(box.width > 0 && box.height > 0) || getComputedStyle(this).visibility !== 'visible') return false;
  if (page) return box.right + view.scrollX > 0 && box.bottom + view.scrollY > 0;
  return new Promise((done) => {
    new IntersectionObserver((seen, o) => { o.disconnect(); done(seen[0].isIntersecting); }).observe(this);
    setTimeout(() => done(null), 1000);
  });
}`;

// SWAPPED_FRAME_MS is how long an action waits for a frame from another site
// to load once it is in its own process.
const SWAPPED_FRAME_MS = 5_000;

// frameIndex finds a tab's cross-origin frames (ADR-20261128180713 §4): the
// frames a page script's contentDocument walk cannot enter. An in-process
// one is reached through an isolated world in its frame; an out-of-process
// one through its own session, attached flat on the tab's connection. Each
// frame's own same-origin iframes are the snapshot script's to walk.
export function frameIndex(cdp) {
  // remotes are the tab's out-of-process frames, by frame id: their
  // session and the session they were attached through (their parent's).
  const remotes = new Map();
  const attaching = new Set();
  // owners are, by frame id, the session its owner element is in and the
  // frame that is in, as payments last saw them.
  const owners = new Map();
  let attached = null;
  let attachFailed = false;
  cdp.on('Target.attachedToTarget', ({ sessionId, targetInfo }, parent) => {
    if (targetInfo && targetInfo.type === 'iframe') {
      remotes.set(targetInfo.targetId, { session: sessionId, parent, url: targetInfo.url || '', parentId: targetInfo.parentFrameId || '' });
      const p = cdp.send('Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: false, flatten: true }, sessionId)
        .catch(() => {}).finally(() => attaching.delete(p));
      attaching.add(p);
    }
  });
  cdp.on('Target.detachedFromTarget', ({ sessionId }) => {
    for (const [id, r] of remotes) {
      if (r.session === sessionId) {
        remotes.delete(id);
      }
    }
  });
  // The attach events of the frames already there come before its answer.
  const attach = () => (attached = attached || cdp.send('Target.setAutoAttach',
    { autoAttach: true, waitForDebuggerOnStart: false, flatten: true }).catch(() => {
    attachFailed = true;
  }));
  // quad is a frame owner's content box in its session's viewport, or
  // null when it is not rendered.
  const quad = async (frameId, session) => {
    try {
      const { backendNodeId } = await cdp.send('DOM.getFrameOwner', { frameId }, session);
      const { model } = await cdp.send('DOM.getBoxModel', { backendNodeId }, session);
      return model.width > 0 && model.height > 0 ? { x: model.content[0], y: model.content[1], node: backendNodeId } : null;
    } catch {
      return null;
    }
  };
  return {
    // loaded says whether an out-of-process frame's document has loaded.
    async loaded(frameId) {
      await attach();
      const r = remotes.get(frameId);
      return !!r && cdp.send('Runtime.evaluate', { expression: "document.readyState === 'complete'", returnByValue: true }, r.session)
        .then((v) => v.result.value === true, () => false);
    },
    // list answers the tab's cross-origin roots, at most CROSS_FRAMES_MAX
    // and FRAME_DEPTH deep: in each session (the tab's, then each
    // out-of-process frame's), its in-process frames whose origin is not
    // their parent's, then the out-of-process frames attached through it.
    async list() {
      await attach();
      const out = [];
      const full = () => out.length >= CROSS_FRAMES_MAX;
      const inProcess = async (node, session, host, parentOrigin, depth) => {
        if (full() || depth > FRAME_DEPTH) {
          return;
        }
        const { frame } = node;
        if (remotes.has(frame.id)) {
          return; // its own session lists it
        }
        if (crossRoot(frame.securityOrigin, parentOrigin)) {
          const at = await quad(frame.id, session);
          if (!at) {
            return;
          }
          out.push({ url: frame.url, origin: frame.securityOrigin, frameId: frame.id, session, ownerSession: session,
            owner: at.node, host, depth });
        }
        for (const child of node.childFrames || []) {
          await inProcess(child, session, host, frame.securityOrigin, depth + 1);
        }
      };
      const visit = async (session, host, depth) => {
        const tree = await cdp.send('Page.getFrameTree', {}, session).catch(() => null);
        if (!tree) {
          return;
        }
        for (const child of tree.frameTree.childFrames || []) {
          await inProcess(child, session, host, tree.frameTree.frame.securityOrigin, depth + 1);
        }
        if (depth + 1 > FRAME_DEPTH) {
          return;
        }
        // In the order they sit on the page, so refs keep their numbers
        // from one snapshot to the next whatever order they attached in.
        const here = [];
        for (const [frameId, r] of remotes) {
          if (r.parent === session) {
            const at = await quad(frameId, session);
            if (at) {
              here.push({ frameId, r, at });
            }
          }
        }
        here.sort((a, b) => a.at.y - b.at.y || a.at.x - b.at.x);
        for (const { frameId, r, at } of here) {
          const own = full() ? null : await cdp.send('Page.getFrameTree', {}, r.session).catch(() => null);
          if (!own) {
            continue;
          }
          const entry = { url: own.frameTree.frame.url, origin: own.frameTree.frame.securityOrigin, frameId, session: r.session,
            ownerSession: session, owner: at.node, host, depth: depth + 1 };
          out.push(entry);
          await visit(r.session, entry, depth + 1);
        }
      };
      await visit(undefined, null, 0);
      for (const f of out) {
        const world = await cdp.send('Page.createIsolatedWorld', { frameId: f.frameId, worldName: 'gregale-act' }, f.session).catch(() => null);
        f.contextId = world ? world.executionContextId : 0;
      }
      return out.filter((f) => f.contextId);
    },
    // payments answers every frame whose card details pictures leave out,
    // rendered or not and however deep: all is true in a payment provider's
    // frame, false for a hosted checkout, where only card fields are. A
    // frame's same-origin and about: children go with it. closed are its
    // closed shadow roots. It throws when such a frame, or one that may be
    // such, cannot be read; other frames never stop it.
    async payments() {
      await attach();
      while (attaching.size > 0) {
        await Promise.all(attaching);
      }
      if (attachFailed) {
        throw new Error("the page's frames could not be read");
      }
      const out = [];
      owners.clear();
      const walk = (node, session, parent) => {
        const { frame } = node;
        if (parent && remotes.has(frame.id)) {
          return;
        }
        if (parent) {
          owners.set(frame.id, { session, parentId: parent.id });
        } else if (remotes.has(frame.id)) {
          const r = remotes.get(frame.id);
          owners.set(frame.id, { session: r.parent, parentId: r.parentId || frame.parentId || '' });
        }
        const inherits = parent && (/^about:/.test(frame.url) || !crossRoot(frame.securityOrigin, parent.origin));
        let all = inherits ? parent.all : null;
        if (all === null && (paymentFrame(frame.url) || paymentFrame(frame.securityOrigin || ''))) {
          all = !!parent || session !== undefined;
        }
        if (all !== null) {
          out.push({ frameId: frame.id, session, all, closed: [] });
        }
        for (const child of node.childFrames || []) {
          walk(child, session, { id: frame.id, origin: frame.securityOrigin, all });
        }
      };
      walk((await cdp.send('Page.getFrameTree')).frameTree, undefined, null);
      await Promise.all([...remotes].map(async ([id, r]) => {
        let timer;
        const tree = await Promise.race([cdp.send('Page.getFrameTree', {}, r.session).catch(() => null),
          new Promise((done) => {
            timer = setTimeout(() => done(null), 1500);
          })]);
        clearTimeout(timer);
        if (tree) {
          walk(tree.frameTree, r.session, null);
        } else if (remotes.get(id) === r && (!r.url || paymentFrame(r.url))) {
          throw new Error('a payment frame could not be read');
        }
      }));
      for (const session of new Set(out.map((f) => f.session))) {
        const here = new Map(out.filter((f) => f.session === session).map((f) => [f.frameId, f]));
        const { root } = await cdp.send('DOM.getDocument', { depth: -1, pierce: true }, session);
        await cdp.send('DOM.disable', {}, session).catch(() => {});
        const todo = [[root, root.frameId || (await cdp.send('Page.getFrameTree', {}, session)).frameTree.frame.id]];
        while (todo.length > 0) {
          const [node, frameId] = todo.pop();
          for (const child of node.children || []) {
            todo.push([child, frameId]);
          }
          for (const shadow of node.shadowRoots || []) {
            if (shadow.shadowRootType === 'closed') {
              here.get(frameId)?.closed.push(shadow.backendNodeId);
            }
            todo.push([shadow, frameId]);
          }
          if (node.contentDocument) {
            todo.push([node.contentDocument, node.frameId || frameId]);
          }
        }
        for (const f of here.values()) {
          f.contextId = (await cdp.send('Page.createIsolatedWorld', { frameId: f.frameId, worldName: 'gregale-cards' }, session)).executionContextId;
        }
      }
      return out;
    },
    // inView answers whether a frame payments listed shows in the tab's
    // viewport, or with page anywhere on its page; null when that cannot be
    // told. The frame itself is not asked: it may be slow to draw.
    async inView(frameId, page = false) {
      const owner = owners.get(frameId);
      if (!owner) {
        return true;
      }
      const { backendNodeId } = await cdp.send('DOM.getFrameOwner', { frameId }, owner.session);
      const { object } = await cdp.send('DOM.resolveNode', { backendNodeId }, owner.session);
      const { result } = await cdp.send('Runtime.callFunctionOn', { objectId: object.objectId, functionDeclaration: FRAME_IN_VIEW,
        arguments: [{ value: page }], returnByValue: true, awaitPromise: true }, owner.session);
      if (typeof result.value === 'boolean') {
        return result.value;
      }
      return owners.has(owner.parentId) && (await this.inView(owner.parentId, page)) === false ? false : null;
    },
    // showFrame scrolls a frame payments listed into view.
    async showFrame(frameId) {
      const owner = owners.get(frameId);
      const { backendNodeId } = await cdp.send('DOM.getFrameOwner', { frameId }, owner.session);
      const { object } = await cdp.send('DOM.resolveNode', { backendNodeId }, owner.session);
      await cdp.send('Runtime.callFunctionOn', { objectId: object.objectId,
        functionDeclaration: "function () { this.scrollIntoView({ block: 'center', behavior: 'instant' }); }" }, owner.session);
    },
    // offset is a frame's viewport in the tab's, in CSS pixels.
    async offset(f) {
      if (!f) {
        return { x: 0, y: 0 };
      }
      const base = await this.offset(f.host);
      const { model } = await cdp.send('DOM.getBoxModel', { backendNodeId: f.owner }, f.ownerSession);
      return { x: base.x + model.content[0], y: base.y + model.content[1] };
    },
    // reveal scrolls a frame's owner, and its owners', into view.
    async reveal(f) {
      if (!f) {
        return;
      }
      await this.reveal(f.host);
      await cdp.send('DOM.scrollIntoViewIfNeeded', { backendNodeId: f.owner }, f.ownerSession).catch(() => {});
    },
  };
}

// evalIn evaluates expression in a frame the index found, or with no frame
// in the page, and answers its value.
export async function evalIn(cdp, frame, expression, what = 'the snapshot script') {
  const params = { expression, returnByValue: true };
  if (frame) {
    params.contextId = frame.contextId;
  }
  const { result, exceptionDetails } = await cdp.send('Runtime.evaluate', params, frame ? frame.session : undefined);
  if (exceptionDetails) {
    throw new Error(`the page refused ${what}`);
  }
  return result.value;
}

// frameSnapshot adds a tab's cross-origin frames to its page's snapshot:
// their elements, numbered on from the page's and marked with their
// frame's origin, and their text under their URLs, all within maxChars and
// the snapshot's element limit (ADR-20261128180713 §4).
export async function frameSnapshot(cdp, frames, snap, maxChars, limit = ACT_ELEMENTS_MAX) {
  let text = snap.text;
  let truncated = snap.truncated;
  // Every frame's old refs go first, so a frame this snapshot does not
  // number (past the limit, or its script failed) keeps none another
  // frame now has.
  for (const f of frames) {
    await evalIn(cdp, f, CLEAR_REFS).catch(() => {});
  }
  for (const f of frames) {
    if (snap.elements.length >= limit) {
      snap.more_elements = true;
      break;
    }
    const r = await evalIn(cdp, f, snapshotScript(maxChars, limit - snap.elements.length, snap.elements.length + 1)).catch(() => null);
    if (!r) {
      continue;
    }
    const origin = f.origin && f.origin !== 'null' ? f.origin : (() => { try { return new URL(f.url).origin; } catch { return ''; } })();
    // A payment frame's field values (a card a person typed in the live
    // view) never reach the agent.
    const payment = !!paymentFrame(f.url);
    for (const e of r.elements) {
      const el = { ...e, frame: origin };
      if (payment) {
        delete el.value;
      }
      snap.elements.push(el);
    }
    snap.more_elements = snap.more_elements || r.more_elements;
    if (r.text.trim() && !truncated) {
      text += '\n\n[frame ' + r.url + ']\n' + r.text;
    }
  }
  const all = Array.from(text);
  if (all.length > maxChars) {
    text = all.slice(0, maxChars).join('');
    truncated = true;
  }
  snap.text = text;
  snap.truncated = truncated;
  return snap;
}

// pointScript is refScript for a query act built: a ref's, or the
// attribute it marked a selector's element with (ADR-20261211201414 §1).
export function pointScript(query) {
  return `(() => {
  const find = ${FRAME_FIND};
  const hit = find('${query}');
  if (!hit) return null;
  hit.el.scrollIntoView({ block: 'center', inline: 'center' });
  // Scrolling can move the frame the element is in: read its offset again.
  const at = find('${query}') || hit;
  const box = at.el.getBoundingClientRect();
  return { x: at.dx + box.left + box.width / 2, y: at.dy + box.top + box.height / 2 };
})()`;
}

// clearScript focuses the element of a query act built and clears what it
// holds, so type replaces it.
function clearScript(query) {
  return `(() => {
  const hit = ${FRAME_FIND}('${query}');
  if (!hit) return false;
  const el = hit.el;
  // What type_secret typed is replaced, and its cover goes with it.
  if (el.hasAttribute('data-gregale-secret')) {
    // Deleted as a person would, so the page hears of it.
    el.focus();
    if (typeof el.select === 'function') el.select();
    el.ownerDocument.execCommand('delete');
    if (!el.value) {
      el.removeAttribute('data-gregale-secret');
      el.style.removeProperty('-webkit-text-security');
    }
  }
  el.focus();
  if ('value' in el && typeof el.select === 'function') { el.select(); }
  else if (el.isContentEditable) { el.ownerDocument.getSelection().selectAllChildren(el); }
  return true;
})()`;
}

async function cdpJSON(port, method, path) {
  return new Promise((resolve, reject) => {
    const req = http.request({ host: '127.0.0.1', port, method, path }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        try {
          resolve(JSON.parse(Buffer.concat(chunks).toString('utf8')));
        } catch {
          reject(new Error(`the browser answered ${path} with no JSON`));
        }
      });
    });
    req.on('error', reject);
    req.end();
  });
}

// stateDir holds what act keeps between actions: the session's tabs.
// It is /run/gregale-browser where this uid can make it, else a directory
// in /tmp: a guest without a writable /run, or a tenant uid on a read-only
// rootfs, still keeps state, and every invocation in the guest settles on
// the same place because the choice depends only on the filesystem.
let resolvedStateDir = '';
export function stateDir() {
  if (process.env.GREGALE_BROWSER_STATE) {
    return process.env.GREGALE_BROWSER_STATE;
  }
  if (!resolvedStateDir) {
    resolvedStateDir = '/run/gregale-browser';
    try {
      mkdirSync(resolvedStateDir, { recursive: true, mode: 0o700 });
      accessSync(resolvedStateDir, fsConstants.W_OK);
    } catch {
      resolvedStateDir = '/tmp/gregale-browser-state';
    }
  }
  return resolvedStateDir;
}

// readTabs reads the session's tabs: their target IDs in the order they
// opened, and the active one (ADR-20261128180713 §3).
export function readTabs(dir = stateDir()) {
  try {
    const s = JSON.parse(readFileSync(join(dir, 'tabs.json'), 'utf8'));
    return { order: Array.isArray(s.order) ? s.order.filter((id) => typeof id === 'string') : [], active: typeof s.active === 'string' ? s.active : '' };
  } catch {
    return { order: [], active: '' };
  }
}

function writeTabs(s, dir = stateDir()) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const tmp = join(dir, `tabs.json.${process.pid}`);
  writeFileSync(tmp, JSON.stringify({ order: s.order, active: s.active }), { mode: 0o600 });
  renameSync(tmp, join(dir, 'tabs.json'));
}

// reconcileTabs folds the browser's page targets into the kept tabs: tabs
// that closed leave, pages the session did not open itself (a link with
// target=_blank, window.open) join and the newest becomes active, and
// pages past max are returned to close. pages lists targets newest first,
// as Chromium's /json/list does.
export function reconcileTabs(kept, pages, max = TABS_MAX) {
  const live = new Set(pages.map((p) => p.id));
  const order = kept.order.filter((id) => live.has(id));
  const fresh = pages.map((p) => p.id).filter((id) => !order.includes(id)).reverse();
  let active = live.has(kept.active) ? kept.active : '';
  const close = [];
  for (const id of fresh) {
    if (order.length >= max) {
      close.push(id);
      continue;
    }
    order.push(id);
    active = id;
  }
  if (!active && order.length > 0) {
    active = order[order.length - 1];
  }
  return { order, active, close };
}

// tabsView is the snapshot's tabs, numbered from 1 in the order they
// opened.
// current, the snapshot of the active tab, fills that tab's URL and title
// when the target list has none yet: a tab a click just opened is listed
// before it commits its first navigation.
export function tabsView(state, pages, current = null) {
  const byID = new Map(pages.map((p) => [p.id, p]));
  return state.order.map((id, i) => {
    const active = id === state.active;
    const fill = active && current && !byID.get(id)?.url;
    const url = (fill ? current.url : byID.get(id)?.url) || '';
    const title = (fill ? current.title : byID.get(id)?.title) || '';
    return { tab: i + 1, url, title: Array.from(title).slice(0, 200).join(''), active };
  });
}

async function pageTargets(port) {
  return (await cdpJSON(port, 'GET', '/json/list')).filter((t) => t.type === 'page');
}

// syncTabs reads the browser's pages, folds them into the kept tabs,
// closes popups past TABS_MAX, opens a blank tab when none is left, and
// keeps the result.
async function syncTabs(port) {
  let pages = await pageTargets(port);
  // A storage state action that ran out of time can leave its background
  // tab (ADR-20261206194509 §3); it is never one of the session's tabs.
  const leftover = pages.filter((p) => storageStatePageURL(p.url));
  for (const p of leftover) {
    await cdpJSON(port, 'GET', `/json/close/${p.id}`).catch(() => {});
  }
  pages = pages.filter((p) => !leftover.includes(p));
  const state = reconcileTabs(readTabs(), pages);
  for (const id of state.close) {
    await cdpJSON(port, 'GET', `/json/close/${id}`).catch(() => {});
  }
  if (state.order.length === 0) {
    const t = await cdpJSON(port, 'PUT', '/json/new?about:blank');
    state.order.push(t.id);
    state.active = t.id;
    pages = [t, ...pages];
  }
  writeTabs(state);
  return { state, pages: pages.filter((p) => !state.close.includes(p.id)), blocked: state.close.length };
}

async function connect(target) {
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', () => reject(new Error('the browser refused the page connection')), { once: true });
  });
  return ws;
}

// SELECT_FN sets a <select>'s chosen options by value or visible label. It
// runs on the element with the values as call arguments: data, never
// script.
const SELECT_FN = `function (values) {
  if (this.tagName !== 'SELECT') return 'ref is not a select';
  const want = new Set(values.map((v) => String(v).trim()));
  let n = 0;
  for (const o of this.options) {
    const on = want.has(o.value) || want.has(o.label.trim()) || want.has(o.text.trim());
    o.selected = on && (this.multiple || n === 0);
    if (on) n++;
  }
  if (n === 0) return 'no option of the select matches';
  this.dispatchEvent(new Event('input', { bubbles: true }));
  this.dispatchEvent(new Event('change', { bubbles: true }));
  return '';
}`;

// TARGET_FN marks the first element matching a CSS selector with attr, for
// an action to act on (ADR-20261211201414 §1): one that is rendered, or any
// with any (an upload's file input and a check's input often hide behind a
// styled label). It answers ok, invalid, none or hidden. The selector is a
// call argument: data, never script.
const TARGET_FN = `function (sel, attr, any) {
  for (const old of this.querySelectorAll('[' + attr + ']')) old.removeAttribute(attr);
  let list;
  try { list = this.querySelectorAll(sel); } catch (e) { return 'invalid'; }
  for (const el of list) {
    const box = el.getBoundingClientRect();
    if (any || (box.width > 0 && box.height > 0 && getComputedStyle(el).visibility !== 'hidden')) {
      el.setAttribute(attr, '');
      return 'ok';
    }
  }
  return list.length ? 'hidden' : 'none';
}`;

// RENDERED_FN reports whether an element matching a selector is rendered,
// for a selector wait; VALID_SELECTOR_FN whether the page parses it.
const RENDERED_FN = `function (sel) {
  for (const el of this.querySelectorAll(sel)) {
    const box = el.getBoundingClientRect();
    if (box.width > 0 && box.height > 0 && getComputedStyle(el).visibility !== 'hidden') return true;
  }
  return false;
}`;
const VALID_SELECTOR_FN = `function (sel) { try { this.querySelector(sel); return true; } catch (e) { return false; } }`;

// CHECK_FN reads whether an element is a checkbox, radio button or switch,
// and its state (ADR-20261211201414 §4): an input of type checkbox or radio,
// or an element whose role is one and that has aria-checked. It marks what
// a click toggles it through with attr: the element, or the label of an
// input with no box.
const CHECK_FN = `function (attr) {
  for (const old of this.ownerDocument.querySelectorAll('[' + attr + ']')) old.removeAttribute(attr);
  let kind = '';
  let checked = false;
  if (this.tagName === 'INPUT' && (this.type === 'checkbox' || this.type === 'radio')) {
    kind = this.type;
    checked = this.checked;
  } else {
    const role = (this.getAttribute('role') || '').toLowerCase();
    const aria = this.getAttribute('aria-checked');
    if (aria !== null && ['checkbox', 'switch', 'menuitemcheckbox'].includes(role)) kind = 'checkbox';
    if (aria !== null && ['radio', 'menuitemradio'].includes(role)) kind = 'radio';
    checked = aria === 'true';
  }
  if (!kind) return { kind: '', checked: false };
  const box = this.getBoundingClientRect();
  const via = (box.width === 0 || box.height === 0) && this.labels && this.labels.length ? this.labels[0] : this;
  via.setAttribute(attr, '');
  return { kind, checked };
}`;

// REF_KINDS are the actions on a ref's element, which may be in a
// cross-origin frame (ADR-20261128180713 §4).
const REF_KINDS = new Set(['click', 'drag', 'check', 'hover', 'type', 'type_secret', 'select', 'upload']);

const FILE_INPUT_FN = `function () { return this.tagName === 'INPUT' && this.type === 'file' ? (this.multiple ? 'multiple' : 'single') : ''; }`;
const HAS_TEXT_FN = `function (t) { return (this.body ? this.body.innerText : '').includes(t); }`;
const PAGE_TEXT_FN = `function () { return this.body ? this.body.innerText : ''; }`;
const URL_HAS_FN = `function (t) { return this.location.href.includes(t); }`;

// actOn takes one action on the session's active tab and returns its
// snapshot. Refs belong to the last snapshot, so an unknown ref fails
// rather than acting elsewhere.
export async function actOn(port, args, dialogs = null) {
  const deadline = Date.now() + args.timeout * 1000;
  let { state, pages } = await syncTabs(port);
  let blocked = 0;
  switch (args.kind) {
    case 'tab_open': {
      if (state.order.length >= TABS_MAX) {
        throw new Error(`the session has its ${TABS_MAX} tabs; close one first`);
      }
      const t = await cdpJSON(port, 'PUT', '/json/new?about:blank');
      state.order.push(t.id);
      state.active = t.id;
      pages = [t, ...pages];
      writeTabs(state);
      break;
    }
    case 'tab_switch':
    case 'tab_close': {
      const id = state.order[args.tab - 1];
      if (!id) {
        throw new Error(`tab ${args.tab} is not open; take a snapshot and use one of its tabs`);
      }
      if (args.kind === 'tab_switch') {
        state.active = id;
      } else {
        await cdpJSON(port, 'GET', `/json/close/${id}`).catch(() => {});
        const at = state.order.indexOf(id);
        state.order.splice(at, 1);
        pages = pages.filter((p) => p.id !== id);
        if (state.active === id) {
          state.active = state.order[Math.min(at, state.order.length - 1)] || '';
        }
      }
      writeTabs(state);
      ({ state, pages } = await syncTabs(port));
      break;
    }
    default:
      break;
  }
  let target = pages.find((p) => p.id === state.active);
  // watchTab is the tab the action is on: the one it started on, then a
  // page it opened.
  let watchTab = target.id;
  let polling = true;
  await cdpJSON(port, 'GET', `/json/activate/${target.id}`).catch(() => {});
  let ws = await connect(target);
  let cdp = cdpSession(ws);
  // frames are the tab's cross-origin frames; frame is the one the
  // action's element is in, null for the page (ADR-20261128180713 §4).
  let frames = frameIndex(cdp);
  let frame = null;
  try {
    let status = 0;
    let loading = false;
    let loaded;
    let load = new Promise((r) => (loaded = r));
    // frameLoads are the ids of the active tab's frames that are loading.
    let frameLoads;
    // net is the tab's requests in flight since the action began, for a
    // network_idle wait (ADR-20261211201414 §5).
    const net = { inflight: new Set(), last: Date.now() };
    const listen = (c) => {
      c.on('Network.requestWillBeSent', (p) => {
        net.inflight.add(p.requestId);
        net.last = Date.now();
      });
      for (const done of ['Network.loadingFinished', 'Network.loadingFailed']) {
        c.on(done, (p) => {
          net.inflight.delete(p.requestId);
          net.last = Date.now();
        });
      }
      const ended = () => {
        loading = false;
        loaded();
        load = new Promise((r) => (loaded = r));
      };
      // A view a page changes without a reload (history.pushState) and a
      // frame it adds start loading too, and fire no load event for the
      // page: they end when the last loading frame stops or is removed.
      const mine = new Set();
      frameLoads = mine;
      const index = frames;
      const stopped = (id) => {
        if (mine.delete(id) && mine.size === 0) {
          ended();
        }
      };
      c.on('Page.frameStartedLoading', (p) => {
        mine.add(p.frameId);
        loading = true;
      });
      c.on('Page.frameStoppedLoading', (p) => stopped(p.frameId));
      c.on('Page.frameDetached', async (p) => {
        // A frame from another site moves to its own process while it loads,
        // and this session hears no more of it: its document is asked.
        if (p.reason === 'swap' && mine.has(p.frameId)) {
          for (const until = Date.now() + SWAPPED_FRAME_MS; Date.now() < until && mine.has(p.frameId);) {
            if (await index.loaded(p.frameId)) {
              break;
            }
            await new Promise((r) => setTimeout(r, 50));
          }
        }
        stopped(p.frameId);
      });
      c.on('Page.loadEventFired', () => {
        mine.clear();
        ended();
      });
      c.on('Network.responseReceived', (p) => {
        if (p.type === 'Document') {
          status = p.response.status;
        }
      });
    };
    const enable = async (c) => {
      await c.send('Page.enable');
      await c.send('Network.enable');
    };
    listen(cdp);
    // ADR-20261206152828 §3-4: the action answers the tab's open dialog, or
    // arms an answer for the first one it opens; without one, a tab whose
    // dialog stays open is reported instead of hanging the action. The
    // tab is polled rather than watched for Page.javascriptDialogOpening:
    // a dialog that opened before this session enabled Page sends none.
    let onBlocked;
    const dialogBlock = new Promise((r) => (onBlocked = r));
    if (dialogs) {
      if (args.dialog) {
        await dialogs.arm(watchTab, args.dialog.accept, args.dialog.text);
      } else {
        const open = await dialogs.open(watchTab);
        if (open) {
          return await dialogBlocked(port, target, open);
        }
      }
      (async () => {
        for (let n = 0; polling;) {
          await new Promise((r) => setTimeout(r, DIALOG_BLOCKED_CHECK_MS));
          const tab = watchTab;
          const d = polling ? await dialogs.open(tab).catch(() => null) : null;
          n = d && tab === watchTab ? n + 1 : 0;
          if (n >= 3) {
            onBlocked(d);
            return;
          }
        }
      })().catch(() => {});
    }
    const left = () => Math.max(0, deadline - Date.now() - 2000);
    // settle waits for a load the action started, or briefly for one to
    // start, leaving time to read the page.
    const settle = async (waitStart) => {
      await new Promise((r) => setTimeout(r, Math.min(waitStart, left())));
      if (loading) {
        let timer;
        await Promise.race([load, new Promise((r) => (timer = setTimeout(r, left())))]);
        clearTimeout(timer);
      }
    };
    const evaluate = (expression) => evalIn(cdp, frame, expression);
    // locate finds the frame a query's element is in: the page's, or the
    // first cross-origin frame that has it.
    const locate = async (q) => {
      if (await evalIn(cdp, null, `!!${FRAME_FIND}('${q}')`)) {
        return null;
      }
      for (const f of await frames.list()) {
        if (await evalIn(cdp, f, `!!${FRAME_FIND}('${q}')`).catch(() => false)) {
          return f;
        }
      }
      return null;
    };
    // noPayment refuses typing into a payment provider's frame unless the
    // session allows it; a person can still type there in the live view.
    // A card field on a provider's own page (a hosted checkout) is refused
    // the same way.
    const noPayment = async () => {
      const host = frame ? paymentFrame(frame.url) : '';
      // A check that cannot run counts as a card field on a provider's page.
      const card = host ? '' : paymentFrame('https://' + (await evaluate(cardFieldScript(query)).catch(async () =>
        new URL(await evalIn(cdp, null, 'location.href').catch(() => 'https://invalid./')).hostname) || 'invalid.') + '/');
      if ((host || card) && !(await sessionPaymentFrames())) {
        throw new Error(`${what()} is ${host ? `in a payment frame on ${host}` : `a card field on ${card}`}; agents do not type ` +
          'into payment providers\' frames or card fields unless the session allows them (allow_payment_frames); a person can ' +
          'fill it in the live view');
      }
    };
    let typed;
    // query finds the action's element: its ref's, or the attribute act
    // marks a selector's element with (ADR-20261211201414 §1), so a
    // selector never renumbers the snapshot's refs.
    let query = refQuery(args.ref);
    const what = () => (args.selector ? `the element of selector ${JSON.stringify(args.selector)}` : `ref ${args.ref}`);
    const refError = () => args.selector ?
      new Error(`${what()} left the page; try the action again`) :
      new Error(`ref ${args.ref} is not on the page; take a snapshot and use one of its refs`);
    const pointIn = async (f, q) => {
      await frames.reveal(f);
      const at = await evalIn(cdp, f, pointScript(q));
      if (!at) {
        return null;
      }
      // Chromium routes input to an out-of-process frame by where the
      // compositor last drew it: let a scroll the frame's owner or the
      // element took reach the screen first.
      if (f) {
        await cdp.send('Runtime.evaluate', { expression: 'new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r(1))))',
          awaitPromise: true }).catch(() => {});
      }
      const off = await frames.offset(f);
      return { x: at.x + off.x, y: at.y + off.y };
    };
    const point = async (q = query) => {
      const at = await pointIn(frame, q);
      if (!at) {
        throw refError();
      }
      return at;
    };
    // callOn runs fn on an object with values as its arguments.
    const callOn = async (objectExpression, fn, values = [], f = frame) => {
      const { result } = await cdp.send('Runtime.evaluate', f ? { expression: objectExpression, contextId: f.contextId } :
        { expression: objectExpression }, f ? f.session : undefined);
      if (!result || !result.objectId) {
        return undefined;
      }
      const r = await cdp.send('Runtime.callFunctionOn', { objectId: result.objectId, functionDeclaration: fn,
        arguments: values.map((value) => ({ value })), returnByValue: true }, f ? f.session : undefined);
      if (r.exceptionDetails) {
        throw new Error('the page refused the action script');
      }
      return { objectId: result.objectId, value: r.result.value };
    };
    const refObject = () => `(${FRAME_FIND}('${query}') || {}).el`;
    // mark marks the element a selector names with attr and answers its
    // query, or fails saying why no element was marked.
    // The page is tried first, then each cross-origin frame; it answers
    // the frame it marked in.
    const mark = async (sel, attr, any) => {
      let hidden = false;
      for (const f of [null, ...(await frames.list().catch(() => []))]) {
        const r = await callOn('document', TARGET_FN, [sel, attr, any], f).catch(() => null);
        switch (r && r.value) {
          case 'ok':
            return { q: `[${attr}]`, f };
          case 'invalid':
            if (!f) {
              throw new Error(`selector ${JSON.stringify(sel)} is not a CSS selector the page parses`);
            }
            break;
          case 'hidden':
            hidden = true;
            break;
          default:
            break;
        }
      }
      throw new Error(hidden ? `no element matching selector ${JSON.stringify(sel)} is rendered` :
        `no element matches selector ${JSON.stringify(sel)}`);
    };
    const mouse = (type, at, extra = {}) => cdp.send('Input.dispatchMouseEvent', { type, x: at.x, y: at.y, ...extra });
    const key = async (name) => {
      const k = ACT_KEYS[name];
      await cdp.send('Input.dispatchKeyEvent', { type: k.text ? 'keyDown' : 'rawKeyDown', ...k });
      await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: k.key, code: k.code, windowsVirtualKeyCode: k.windowsVirtualKeyCode });
    };
    // drag presses at from, moves in steps to where target answers and
    // releases there, replaying a native HTML5 drag.
    const drag = async (from, target) => {
      let dragData = null;
      let dragging = true;
      cdp.on('Input.dragIntercepted', (p) => {
        if (dragging) {
          dragData = p.data;
        }
      });
      await cdp.send('Input.setInterceptDrags', { enabled: true });
      try {
        await mouse('mouseMoved', from);
        await mouse('mousePressed', from, { button: 'left', buttons: 1, clickCount: 1 });
        await mouse('mouseMoved', { x: from.x + 4, y: from.y + 4 }, { button: 'left', buttons: 1 });
        const to = await target();
        for (let i = 1; i <= DRAG_STEPS; i++) {
          await mouse('mouseMoved', { x: from.x + ((to.x - from.x) * i) / DRAG_STEPS, y: from.y + ((to.y - from.y) * i) / DRAG_STEPS },
            { button: 'left', buttons: 1 });
        }
        if (dragData) {
          for (const type of ['dragEnter', 'dragOver', 'drop']) {
            await cdp.send('Input.dispatchDragEvent', { type, x: to.x, y: to.y, data: dragData });
          }
        }
        await mouse('mouseReleased', to, { button: 'left', buttons: 0, clickCount: 1 });
      } finally {
        dragging = false;
        await cdp.send('Input.setInterceptDrags', { enabled: false }).catch(() => {});
      }
    };
    // chord presses a key or chord wherever the focus is. Only Tab and
    // Escape, which leave a field, go to a payment provider's.
    const chord = async (k) => {
      if (k.key !== 'Tab' && k.key !== 'Escape') {
        await noFocusedPayment();
      }
      await cdp.send('Input.dispatchKeyEvent', { type: k.text ? 'keyDown' : 'rawKeyDown', ...k });
      await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: k.key, code: k.code, modifiers: k.modifiers, windowsVirtualKeyCode: k.windowsVirtualKeyCode });
    };
    const noFocusedPayment = async () => {
      const focused = await focusedPayment(cdp, frames);
      if (focused && !(await sessionPaymentFrames())) {
        throw new Error(`the focus is in a ${focused.what} on ${focused.host}; agents do not type into payment providers' frames or card ` +
          'fields unless the session allows them (allow_payment_frames); a person can fill it in the live view');
      }
    };
    const work = (async () => {
      // Enabling Page on a tab whose dialog is open waits for the dialog,
      // so it runs in the race with the blocked-tab check.
      await enable(cdp);
      let waitMet;
      if (args.selector && args.kind !== 'wait') {
        ({ q: query, f: frame } = await mark(args.selector, 'data-gregale-target', args.kind === 'upload' || args.kind === 'check'));
      } else if (args.ref && REF_KINDS.has(args.kind)) {
        frame = await locate(query);
      }
      switch (args.kind) {
        case 'navigate':
        case 'tab_open': {
          const nav = await navigateThroughNetworkChange(cdp, args.value);
          if (nav.errorText === 'net::ERR_ABORTED') {
            // The URL answered with a download (or no content): the page stays
            // where it was and the result's downloads report the file
            // (ADR-20261201180101 §2).
            await settle(500);
            break;
          }
          if (nav.errorText) {
            throw new Error(`could not load ${args.value}: ${nav.errorText}`);
          }
          // No loader: the URL differs only in its #fragment, so nothing loads.
          if (nav.loaderId) {
            loading = true;
          }
          await settle(0);
          break;
        }
        case 'click': {
          // ADR-20261211201414 §2: a double click is two press and release
          // pairs with click counts 1 then 2, as a person's is.
          const at = await point();
          for (let n = 1; n <= (args.clicks || 1); n++) {
            for (const type of ['mousePressed', 'mouseReleased']) {
              await mouse(type, at, { button: args.button || 'left', clickCount: n });
            }
          }
          await settle(500);
          break;
        }
        case 'drag': {
          // ADR-20261211201414 §3: press on the source, move in steps to the
          // target and release. A native HTML5 drag does not start from
          // synthetic mouse events, so it is intercepted and replayed at
          // the target with Input.dispatchDragEvent.
          const from = await point();
          const drop = args.toSelector ? await mark(args.toSelector, 'data-gregale-drop', false) :
            { q: refQuery(args.toRef), f: await locate(refQuery(args.toRef)) };
          await drag(from, async () => {
            const to = await pointIn(drop.f, drop.q);
            if (!to) {
              throw new Error(args.toSelector ? 'the drop target left the page' :
                `ref ${args.toRef} is not on the page; take a snapshot and use one of its refs`);
            }
            return to;
          });
          await settle(300);
          break;
        }
        case 'check': {
          // ADR-20261211201414 §4: read the state, click only when it
          // differs, and read it again.
          const read = async () => {
            const r = await callOn(refObject(), CHECK_FN, ['data-gregale-toggle']);
            if (!r) {
              throw refError();
            }
            return r.value;
          };
          const before = await read();
          if (!before.kind) {
            throw new Error(`${what()} is not a checkbox, radio button or switch`);
          }
          if (before.checked === args.checked) {
            break;
          }
          if (before.kind === 'radio' && !args.checked) {
            throw new Error('a radio button is unticked by choosing another of its options');
          }
          const at = await point('[data-gregale-toggle]');
          for (const type of ['mousePressed', 'mouseReleased']) {
            await mouse(type, at, { button: 'left', clickCount: 1 });
          }
          await settle(300);
          if ((await read()).checked !== args.checked) {
            throw new Error(`clicking ${what()} did not ${args.checked ? 'tick' : 'untick'} it`);
          }
          break;
        }
        case 'hover': {
          const at = await point();
          await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: at.x, y: at.y });
          await settle(300);
          break;
        }
        case 'type': {
          await noPayment();
          await point();
          if (!(await evaluate(clearScript(query)))) {
            throw refError();
          }
          await cdp.send('Input.insertText', { text: args.value });
          if (args.submit) {
            await key('Enter');
            await settle(500);
          }
          break;
        }
        case 'type_secret': {
          // ADR-20261202083459 amendment 2.
          await noPayment();
          await point();
          typed = await typeSecret(cdp, frame, query, args);
          if (!typed) {
            throw refError();
          }
          if (args.submit) {
            await key('Enter');
            await settle(500);
          }
          break;
        }
        case 'select': {
          await noPayment();
          await point();
          const r = await callOn(refObject(), SELECT_FN, [args.values]);
          if (!r) {
            throw refError();
          }
          if (r.value) {
            throw new Error(`select: ${r.value}`);
          }
          await settle(300);
          break;
        }
        case 'upload': {
          await point();
          const r = await callOn(refObject(), FILE_INPUT_FN);
          if (!r) {
            throw refError();
          }
          if (!r.value) {
            throw new Error(`${what()} is not a file input`);
          }
          if (r.value === 'single' && args.values.length > 1) {
            throw new Error(`${what()} takes one file`);
          }
          for (const p of args.values) {
            if (!existsSync(p)) {
              throw new Error(`upload: ${p} does not exist; write it into the session's workspace first`);
            }
          }
          await cdp.send('DOM.setFileInputFiles', { files: args.values, objectId: r.objectId }, frame ? frame.session : undefined);
          await settle(300);
          break;
        }
        case 'wait': {
          const until = Date.now() + (args.waitFor === 'ms' ? Math.min(args.ms, left()) : left());
          // anyFrame reports whether fn holds on the page's document or a
          // cross-origin frame's, the frames read again each check.
          const anyFrame = async (fn, values) => {
            for (const f of [null, ...(await frames.list().catch(() => []))]) {
              if ((await callOn('document', fn, values, f).catch(() => null))?.value) {
                return true;
              }
            }
            return false;
          };
          const met = async () => {
            switch (args.waitFor) {
              case 'text':
                // Once a secret was typed, only text act would answer
                // counts, so a wait cannot confirm a guess.
                if (existsSync(secretsMarker())) {
                  for (const f of [null, ...(await frames.list().catch(() => []))]) {
                    const text = (await callOn('document', PAGE_TEXT_FN, [], f).catch(() => null))?.value;
                    if (text && (await withoutSecrets(text)).includes(args.value)) {
                      return true;
                    }
                  }
                  return false;
                }
                return anyFrame(HAS_TEXT_FN, [args.value]);
              case 'url_contains':
                if (existsSync(secretsMarker())) {
                  return (await withoutSecrets(await evaluate('location.href'))).includes(args.value);
                }
                return !!(await callOn('window', URL_HAS_FN, [args.value]))?.value;
              case 'ref_gone':
                return !(await locate(query)) && !(await evalIn(cdp, null, `!!${refObject()}`));
              case 'load':
                return !loading && (await evaluate('document.readyState')) === 'complete';
              case 'selector':
                return anyFrame(RENDERED_FN, [args.selector]);
              case 'network_idle':
                return !loading && net.inflight.size === 0 && Date.now() - net.last >= NETWORK_IDLE_MS;
              default:
                return false;
            }
          };
          if (args.waitFor === 'selector' && !(await callOn('document', VALID_SELECTOR_FN, [args.selector]))?.value) {
            throw new Error(`selector ${JSON.stringify(args.selector)} is not a CSS selector the page parses`);
          }
          waitMet = args.waitFor === 'ms';
          while (Date.now() < until) {
            if (args.waitFor !== 'ms' && (await met().catch(() => false))) {
              waitMet = true;
              break;
            }
            await new Promise((r) => setTimeout(r, Math.min(250, Math.max(0, until - Date.now()))));
          }
          break;
        }
        case 'click_at': {
          await mouse('mouseMoved', args.at);
          for (let n = 1; n <= (args.clicks || 1); n++) {
            for (const type of ['mousePressed', 'mouseReleased']) {
              await mouse(type, args.at, { button: args.button || 'left', clickCount: n });
            }
          }
          writePointer({ ...args.at, down: false });
          await settle(500);
          break;
        }
        case 'move_to': {
          const down = readPointer()?.down === true;
          await mouse('mouseMoved', args.at, down ? { button: 'left', buttons: 1 } : {});
          writePointer({ ...args.at, down });
          await settle(300);
          break;
        }
        case 'mouse_down':
        case 'mouse_up': {
          const at = readPointer();
          if (!at) {
            throw new Error(`${args.kind}: move the pointer to a point first`);
          }
          const down = args.kind === 'mouse_down';
          await mouse(down ? 'mousePressed' : 'mouseReleased', at, { button: 'left', buttons: down ? 1 : 0, clickCount: 1 });
          writePointer({ ...at, down });
          await settle(down ? 0 : 500);
          break;
        }
        case 'drag_to':
          await drag(args.at, async () => args.toAt);
          writePointer({ ...args.toAt, down: false });
          await settle(500);
          break;
        case 'scroll_at': {
          const at = args.at || readPointer() || (await evalIn(cdp, null, '({ x: Math.floor(innerWidth / 2), y: Math.floor(innerHeight / 2) })'));
          const px = (args.amount || 3) * WHEEL_PX * (args.direction === 'up' || args.direction === 'left' ? -1 : 1);
          const across = args.direction === 'left' || args.direction === 'right';
          await mouse('mouseWheel', at, { deltaX: across ? px : 0, deltaY: across ? 0 : px });
          await settle(300);
          break;
        }
        case 'type_text':
          // A line break or a tab is the key, as on a desktop: it may move
          // the focus, so each part is checked where it goes.
          for (const part of args.value.replace(/\r\n?/g, '\n').split(/([\n\t])/)) {
            if (part === '\n' || part === '\t') {
              await chord({ ...ACT_KEYS[part === '\n' ? 'Enter' : 'Tab'], modifiers: 0 });
            } else if (part) {
              await noFocusedPayment();
              await cdp.send('Input.insertText', { text: part });
            }
          }
          await settle(300);
          break;
        case 'keys':
          for (const k of args.values) {
            await chord(keyChord(k));
          }
          await settle(300);
          break;
        case 'press':
          await key(args.key);
          await settle(300);
          break;
        case 'scroll':
          await evaluate(`window.scrollBy(0, ${args.direction === 'up' ? -1 : 1} * Math.round(window.innerHeight * 0.9))`);
          break;
        case 'back': {
          const history = await cdp.send('Page.getNavigationHistory');
          if (history.currentIndex < 1) {
            throw new Error('there is no page to go back to');
          }
          await cdp.send('Page.navigateToHistoryEntry', { entryId: history.entries[history.currentIndex - 1].id });
          loading = true;
          await settle(0);
          break;
        }
        default:
          break;
      }
      frame = null;
      // A page the action opened (a link with target=_blank, window.open)
      // becomes the active tab, and the snapshot reads it.
      const after = await syncTabs(port);
      blocked += after.blocked;
      if (after.state.active !== target.id) {
        ws.close();
        target = after.pages.find((p) => p.id === after.state.active);
        // The opened page's dialogs are the action's now: an answer its
        // first tab did not use moves with it, and the blocked check
        // watches it (ADR-20261206152828 §3).
        const from = watchTab;
        watchTab = target.id;
        if (dialogs && args.dialog && (await dialogs.disarm(from))) {
          await dialogs.arm(watchTab, args.dialog.accept, args.dialog.text);
        }
        await cdpJSON(port, 'GET', `/json/activate/${target.id}`).catch(() => {});
        ws = await connect(target);
        cdp = cdpSession(ws);
        frames = frameIndex(cdp);
        status = 0;
        listen(cdp);
        await enable(cdp);
        if ((await evaluate('document.readyState')) !== 'complete') {
          // The page began loading before this session listened. Its main
          // frame has the tab's id; without it a frame of the page that
          // stops would end the wait.
          frameLoads.add(target.id);
          loading = true;
          await settle(0);
        }
      }
      // Typed secrets are taken out before the text is cut to maxChars.
      const secret = existsSync(secretsMarker());
      const maxChars = args.maxChars + (secret ? SECRET_SLACK : 0);
      const snap = await frameSnapshot(cdp, await frames.list().catch(() => []), await evaluate(snapshotScript(maxChars)), maxChars);
      if (secret) {
        Object.assign(snap, await textWithoutSecrets(snap.text, snap.truncated, args.maxChars));
      }
      const page = { url: snap.url, title: snap.title, status, elements: snap.elements, more_elements: snap.more_elements,
        text: snap.text, truncated: snap.truncated, tabs: tabsView(after.state, after.pages, snap) };
      if (blocked > 0) {
        page.popups_blocked = blocked;
      }
      if (waitMet !== undefined) {
        page.wait_met = waitMet;
      }
      if (typed) {
        page.typed_secret = typed;
      }
      const challenge = await detectChallenge(() => evaluate(CHALLENGE_SIGNALS));
      if (challenge) {
        page.challenge = challenge;
      }
      if (args.screenshot) {
        const shot = await captureCovered([cardMask(cdp, frames)], async () => {
          if (args.fullPage) {
            const view = await evaluate('({dpr: devicePixelRatio})').catch(() => null);
            return fullPageScreenshot(cdp, watchTab, view, args.screenshot);
          }
          return writeScreenshot(args.screenshot, await cdp.send('Page.captureScreenshot', { ...VIEWPORT_SCREENSHOT }));
        }, deadline - 1_000, args.fullPage ? 'page' : 'view');
        if (!shot) {
          rmSync(args.screenshot, { force: true });
        }
        Object.assign(page, shot || { screenshot_withheld: true });
      }
      return page;
    })();
    work.catch(() => {});
    const out = await Promise.race([work, dialogBlock.then((d) => ({ [DIALOG_BLOCKED]: d }))]);
    if (out && out[DIALOG_BLOCKED]) {
      return await dialogBlocked(port, target, out[DIALOG_BLOCKED]);
    }
    return out;
  } finally {
    polling = false;
    ws.close();
    if (dialogs && args.dialog) {
      await dialogs.disarm(watchTab);
    }
  }
}

const DIALOG_BLOCKED = Symbol('dialog blocked');
// DIALOG_BLOCKED_CHECK_MS spaces act's checks that a dialog its tab opened
// is still open: three in a row and the tab is blocked.
const DIALOG_BLOCKED_CHECK_MS = 250;

// dialogBlocked is act's answer when its tab has a dialog open: the page
// runs no script until the dialog is answered, so there is no snapshot,
// only the tab and the dialog (ADR-20261206152828 §4).
async function dialogBlocked(port, target, d) {
  const { state, pages } = await syncTabs(port);
  const p = pages.find((x) => x.id === target.id) || target;
  return { url: p.url || '', title: p.title || '', status: 0, elements: [], text: '', truncated: false,
    tabs: tabsView(state, pages), dialog_open: dialogOnTab(d, state) };
}

// reportedDialogs are the dialogs an action saw, less the one that stopped
// it: that one is reported once, as dialog_open.
export function reportedDialogs(seen, open) {
  return seen.filter((d) => !(open && d.answer === 'open' && d.tab === open.tab && d.type === open.type && d.message === open.message));
}

// dialogOnTab is a dialog with its tab's number in place of its target ID.
export function dialogOnTab(d, state) {
  const v = { ...d };
  const n = state.order.indexOf(d.tab) + 1;
  if (n > 0) {
    v.tab = n;
  } else {
    delete v.tab;
  }
  return v;
}

// ---- Typed secrets (ADR-20261202083459 amendment 2) ------------------------
//
// act type_secret types a credential the agent only knows by name: vmmd hands
// the value to it on standard input. The value goes into a text field of a
// page on one of the credential's sites, drawn as dots. start keeps the typed
// values in its memory and takes them out of what the agent reads back: every
// act's answer, and the network and console capture. It answers a text with
// them taken out, never a value.

// A one-time code stops being a secret soon after it expires, and six digits
// are common in a page's text.
const SECRET_CODE_MS = 5 * 60_000;
const SECRET_VALUE_MAX = 4096;
const SECRETS_MAX = 64;
// Shorter values are not looked for in texts: they are part of ordinary words.
const SECRET_TEXT_MIN = 4;
// SECRET_SLACK is how much more of a page's text act reads than it answers,
// so a cut never falls inside a secret before it is taken out: more than the
// longest secret takes with every character escaped.
const SECRET_SLACK = 25_000;
// A text cut short elsewhere may end in the start of a secret.
const SECRET_PREFIX_MIN = 6;
const SECRET_REDACTED = '[redacted]';
const SECRET_PIECE = 128;

const SECRET_ENTITIES = { '"': 'quot', "'": 'apos', '<': 'lt', '>': 'gt' };

// secretCharPattern matches c as itself and as a URL, JSON, a script or HTML
// writes it, escaped more than once too. Letters and digits are written as
// they are.
function secretCharPattern(c) {
  if (/[A-Za-z0-9]/.test(c)) {
    return c;
  }
  const code = c.charCodeAt(0);
  const hex = code.toString(16).padStart(2, '0');
  // Each text has one way to match, so a page cannot make a match slow.
  if (c === '%') {
    return `(?:%(?:25)*|\\\\{1,4}(?:u00|x)25|&(?:amp;)*(?:#0*37|#x0*25);)`;
  }
  if (c === '&') {
    return `(?:%(?:25)*26|\\\\{1,4}(?:u00|x)26|&(?:amp;)*(?:(?:#0*38|#x0*26);)?)`;
  }
  const named = SECRET_ENTITIES[c] ? `${SECRET_ENTITIES[c]}|` : '';
  return `(?:%(?:25)*${hex}|\\\\{1,4}(?:u00|x)${hex}|&(?:amp;)*(?:${named}#0*${code}|#x0*${hex});|\\\\{0,4}\\x${hex})`;
}

// secretParts are a value's characters, with a run of spaces and pluses, which
// a form swaps, or of backslashes as one.
function secretParts(value) {
  return (value.trim() || value).match(/[ +]+|\\+|[^ +\\]/g);
}

// secretPatterns match a value in a text. A long value is looked for in
// pieces, since one pattern for all of it is more than a browser's regular
// expressions take. They are built before the value is typed, and an error
// never says what for.
function secretPatterns(value) {
  const parts = secretParts(value);
  const pieces = [];
  for (let i = 0; i < parts.length; i += SECRET_PIECE) {
    // The last piece takes a short rest with it.
    const end = parts.length - i < 2 * SECRET_PIECE ? parts.length : i + SECRET_PIECE;
    pieces.push(parts.slice(i, end).join(''));
    if (end === parts.length) {
      break;
    }
  }
  try {
    const out = pieces.filter((p) => p.trim().length >= SECRET_TEXT_MIN).flatMap((p) => [secretPattern(p), secretBase64Pattern(p)]);
    out.forEach((p) => ''.replace(p, '')); // a pattern too large fails on its first use
    return out;
  } catch {
    throw new Error('no pattern finds this secret in a text');
  }
}

// secretPattern matches a value in a text: each character in any of its
// written forms, a run of spaces as any run, and backslashes doubled or not.
function secretPattern(value) {
  return new RegExp(secretParts(value).map((p) => {
    if (p[0] === ' ' || p[0] === '+') {
      const least = Math.max(1, p.split('+').length - 1);
      return `(?:[\\s+]|%(?:25)*(?:20|2b|0a|09|0d)|\\\\{1,4}(?:u00|x)2b|&(?:amp;)*(?:nbsp|#0*43|#x0*2b);){${least},}`;
    }
    return p[0] === '\\' ? `(?:\\\\{${p.length},}|(?:%(?:25)*5c|\\\\{1,4}(?:u00|x)5c)+)` : secretCharPattern(p);
  }).join(''), 'gi');
}

// secretSpellings are a value as it is and as a form, a URL, JSON and HTML
// commonly write it.
function secretSpellings(value) {
  return [...new Set([value, JSON.stringify(value).slice(1, -1), encodeURIComponent(value), new URLSearchParams({ v: value }).toString().slice(2),
    value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')])];
}

// secretBase64Pattern matches a value inside base64 of a longer text (a Basic
// credential, an encoded body): at each of the three places it can start, the
// characters only it decides, and the ones it shares with its neighbours.
function secretBase64Pattern(value) {
  const cores = new Set();
  for (const spelling of secretSpellings(value)) {
    for (let at = 0; at < 3; at++) {
      const all = Buffer.concat([Buffer.alloc(at), Buffer.from(spelling)]);
      const core = all.toString('base64').slice(Math.ceil((at * 8) / 6), Math.floor((all.length * 8) / 6));
      if (core.length >= SECRET_TEXT_MIN) {
        cores.add(core.replace(/\+/g, '(?:[+-]|%2[Bb])').replace(/\//g, '(?:[/_]|%2[Ff])'));
      }
    }
  }
  return new RegExp(`[A-Za-z0-9+/_-]?(?:${[...cores].sort((a, b) => b.length - a.length).join('|')})[A-Za-z0-9+/_-]?={0,2}`, 'g');
}

// secretStore keeps the session's typed values.
export function secretStore({ now = Date.now } = {}) {
  const values = new Map();
  const kept = () => {
    const out = [];
    for (const [value, s] of values) {
      if (s.until <= now()) {
        values.delete(value);
      } else if (s.patterns) {
        out.push(s);
      }
    }
    return out.sort((a, b) => b.length - a.length);
  };
  const text = (t, all) => {
    let out = t;
    for (const s of all) {
      for (const pattern of s.patterns) {
        out = out.replace(pattern, SECRET_REDACTED);
      }
    }
    out = out.replace(/(?:\[redacted\]){2,}/g, SECRET_REDACTED);
    for (const { spellings } of all) {
      for (const f of spellings) {
        for (let n = Math.min(f.length - 1, out.length); n >= SECRET_PREFIX_MIN; n--) {
          if (out.endsWith(f.slice(0, n))) {
            return out.slice(0, -n) + SECRET_REDACTED;
          }
        }
      }
    }
    return out;
  };
  // base64 is data with the values taken out of what it encodes.
  const base64 = (data, all) => {
    const raw = Buffer.from(data, 'base64').toString('latin1');
    const out = text(raw, all);
    return out === raw ? data : Buffer.from(out, 'latin1').toString('base64');
  };
  const walk = (v, all, captured) => {
    if (typeof v === 'string') {
      return text(v, all);
    }
    if (Array.isArray(v)) {
      return v.map((x) => walk(x, all, captured));
    }
    if (v && typeof v === 'object') {
      const encoded = captured && v.encoding === 'base64';
      return Object.fromEntries(Object.entries(v).map(([k, x]) => [text(k, all),
        encoded && (k === 'body' || k === 'text') && typeof x === 'string' ? base64(x, all) : walk(x, all, captured)]));
    }
    return v;
  };
  const scrub = (work) => (v, ...rest) => {
    const all = values.size > 0 ? kept() : [];
    return all.length > 0 ? work(v, all, ...rest) : v;
  };
  return {
    add(value, code = false) {
      if (typeof value !== 'string' || !/^[\x20-\x7e]+$/.test(value) || value.length > SECRET_VALUE_MAX) {
        throw new Error('a typed secret is 1 to 4096 bytes of printable ASCII');
      }
      if (!values.has(value) && values.size >= SECRETS_MAX) {
        kept(); // the expired ones make room
        if (values.size >= SECRETS_MAX) {
          throw new Error(`a session types at most ${SECRETS_MAX} different secrets`);
        }
      }
      const until = Math.max(values.get(value)?.until || 0, code ? now() + SECRET_CODE_MS : Infinity);
      const spellings = secretSpellings(value);
      const patterns = value.trim().length < SECRET_TEXT_MIN ? null : secretPatterns(value);
      values.set(value, { until, length: value.length, spellings, patterns });
    },
    // scrub answers v, a JSON value, with the typed values taken out.
    scrub: scrub(walk),
    // scrubCapture is scrub of a capture read or a HAR, whose bodies marked
    // base64 are looked through decoded.
    scrubCapture: scrub((v, all) => walk(v, all, true)),
    // scrubBase64 is scrub of what a base64 string encodes.
    scrubBase64: scrub(base64),
  };
}

// secretsMarker is there once the session typed a secret: from then on act
// answers nothing start did not look through.
function secretsMarker(dir = stateDir()) {
  return join(dir, 'secrets-typed');
}

// rememberSecret has start keep value before it is typed.
async function rememberSecret(value, code) {
  try {
    await captureWrite('/secret', { value, code: !!code });
  } catch (err) {
    throw new Error(`the secret was not typed: this session's browser could not keep it out of what it reads back (${err.message})`);
  }
  writeFileSync(secretsMarker(), '', { mode: 0o600 });
}

// withoutSecrets is what act may print of v.
export async function withoutSecrets(v, { marker = secretsMarker(), socket = captureSocket() } = {}) {
  if (!existsSync(marker)) {
    return v;
  }
  return captureWrite('/scrub', { value: v }, socket).then((r) => r.value, () => {
    throw new Error('the action ended, but its answer could not be checked for typed secrets; take a snapshot');
  });
}

// textWithoutSecrets is a page's text, read SECRET_SLACK characters past
// maxChars, with typed secrets taken out and only then cut.
async function textWithoutSecrets(text, truncated, maxChars) {
  const chars = Array.from(await withoutSecrets(text));
  // What a cut left of a secret can only be in the slack.
  const whole = truncated ? Math.max(0, chars.length - SECRET_SLACK) : chars.length;
  return { text: chars.slice(0, Math.min(maxChars, whole)).join(''), truncated: truncated || chars.length > maxChars };
}

// printAnswer prints act's answer, and printFailure why it has none.
async function printAnswer(out) {
  process.stdout.write(JSON.stringify(await withoutSecrets(out)) + '\n');
}

async function printFailure(err) {
  console.log(await withoutSecrets(err.message).catch((e) => e.message));
}

// readSecret reads the value vmmd hands type_secret on standard input.
function readSecret() {
  const raw = readFileSync(0);
  if (raw.length < 1 || raw.length > SECRET_VALUE_MAX || raw.some((b) => b < 0x20 || b > 0x7e)) {
    throw new Error('type_secret reads 1 to 4096 bytes of printable ASCII on standard input');
  }
  return raw.toString('latin1');
}

// TYPE_SECRET_FN runs in a world of its own in the field's frame, so the
// page's scripts cannot answer its checks for it, and checks and types in one
// go, so the page cannot navigate in between. Every page from the field's up
// to the tab must be https and on one of the sites.
const TYPE_SECRET_FN = `function (query, value, sites) {
  const hit = ${FRAME_FIND}(query);
  if (!hit) return null;
  const el = hit.el, win = el.ownerDocument.defaultView;
  if (el.tagName !== 'INPUT' || !/^(text|password|email|tel|search|url|number)$/.test(el.type)) {
    return { problem: 'the element is not a text or password field' };
  }
  if (el.disabled || el.readOnly) return { problem: 'the field cannot be edited' };
  for (const origin of [win.origin, ...win.location.ancestorOrigins]) {
    let u = null;
    try { u = new URL(origin); } catch (e) { return { problem: 'the field is on a page with no address' }; }
    if (u.protocol !== 'https:') return { problem: 'the page ' + origin + ' is not https' };
    const host = u.hostname.toLowerCase().replace(/\\.$/, '');
    if (!sites.some((s) => s.startsWith('*.') ? host.endsWith(s.slice(1)) : host === s)) {
      return { problem: 'the page on ' + host + " is not one of the credential's sites (" + sites.join(', ') + ')' };
    }
  }
  if (el.maxLength > 0 && el.maxLength < value.length) {
    return { problem: 'the field takes only ' + el.maxLength + ' characters, fewer than the credential has' };
  }
  // The value stays drawn as dots for as long as the page is open: in this
  // field, in one the page puts in its place, and when the page restyles it.
  // Without autocomplete, the browser writes the field into neither its form
  // history nor its session file.
  const cover = (e) => {
    if (e.style.getPropertyValue('-webkit-text-security') !== 'disc') e.style.setProperty('-webkit-text-security', 'disc', 'important');
    if (!e.hasAttribute('data-gregale-secret')) e.setAttribute('data-gregale-secret', '');
    if (e.getAttribute('autocomplete') !== 'off') e.setAttribute('autocomplete', 'off');
  };
  const doc = el.ownerDocument, root = el.getRootNode();
  const watched = globalThis.gregaleSecrets || (globalThis.gregaleSecrets = new Map());
  if (value.length >= ${SECRET_TEXT_MIN} && !(watched.get(root) || []).includes(value)) {
    watched.set(root, [...(watched.get(root) || []), value]);
    const look = () => {
      for (const e of root.querySelectorAll('input,textarea')) if (e.value.includes(value)) cover(e);
    };
    new MutationObserver(look).observe(root, { subtree: true, childList: true, attributes: true, attributeFilter: ['style', 'type', 'value'] });
    root.addEventListener('input', look, true);
    // A script that sets a field's value changes nothing an observer sees.
    setInterval(look, 100);
  }
  el.focus();
  if (root.activeElement !== el) return { problem: 'the field did not take the focus' };
  cover(el);
  el.select();
  // A page may take the text and empty the field at once.
  let took = false;
  const typed = () => { took = true; };
  win.addEventListener('input', typed, true);
  doc.execCommand('insertText', false, value);
  win.removeEventListener('input', typed, true);
  if (el.validity.badInput || (!el.value && !took)) return { problem: 'the field did not take the text' };
  return { site: new URL(win.origin).hostname, field: el.type === 'password' ? 'password' : 'text' };
}`;

// typeSecret types args.value into query's field, and answers the site and
// field it went into, or null when the field left the page.
async function typeSecret(cdp, frame, query, args) {
  await rememberSecret(args.value, args.code);
  const session = frame ? frame.session : undefined;
  const frameId = frame ? frame.frameId : (await cdp.send('Page.getFrameTree')).frameTree.frame.id;
  const { executionContextId } = await cdp.send('Page.createIsolatedWorld', { frameId, worldName: 'gregale-secret' }, session);
  const { result, exceptionDetails } = await cdp.send('Runtime.callFunctionOn', { functionDeclaration: TYPE_SECRET_FN, executionContextId,
    arguments: [query, args.value, args.sites].map((value) => ({ value })), returnByValue: true }, session);
  if (exceptionDetails) {
    throw new Error(`${args.name} was not typed: the page could not be checked`);
  }
  if (result.value && result.value.problem) {
    throw new Error(`${args.name} was not typed: ${result.value.problem}`);
  }
  return result.value && { name: args.name, ...result.value };
}

// ---- Playwright MCP (ADR-20261202083459 §4) --------------------------------
//
// act mcp calls one Playwright MCP tool. The first call starts one
// long-lived playwright-mcp on 127.0.0.1:MCP_PORT, attached to the
// session's browser over CDP; every call reuses one MCP session, whose ID is
// kept in the state directory, so the refs of a snapshot stay valid for the
// next call. Images never reach the action's output: browser_take_screenshot's
// image becomes the action's screenshot file, which vmmd stores.

export const MCP_PORT = Number(process.env.GREGALE_BROWSER_MCP_PORT || 8931);
const MCP_PROTOCOL = '2025-06-18';
const MCP_START_SECONDS = 20;

// mcpServerArgs are playwright-mcp's flags. It checks each request's Host
// against --allowed-hosts (its default is localhost:<port>), and act
// speaks to 127.0.0.1.
export function mcpServerArgs(cdpPort, port, dir) {
  return ['--cdp-endpoint', `http://127.0.0.1:${cdpPort}`, '--host', '127.0.0.1', '--port', String(port),
    '--allowed-hosts', `127.0.0.1:${port}`, '--image-responses', 'allow', '--output-dir', join(dir, 'mcp-output')];
}

function mcpSessionFile(dir = stateDir()) {
  return join(dir, 'mcp-session.json');
}

function portOpen(port) {
  return new Promise((resolve) => {
    const s = net.connect({ host: '127.0.0.1', port });
    s.once('connect', () => {
      s.destroy();
      resolve(true);
    });
    s.once('error', () => resolve(false));
  });
}

// ensureMCPServer starts playwright-mcp unless it already answers.
async function ensureMCPServer(cdpPort, deadline) {
  if (await portOpen(MCP_PORT)) {
    return false;
  }
  const dir = stateDir();
  mkdirSync(join(dir, 'mcp-output'), { recursive: true, mode: 0o700 });
  rmSync(mcpSessionFile(dir), { force: true });
  const bin = process.env.GREGALE_PLAYWRIGHT_MCP || 'playwright-mcp';
  // Playwright MCP reads files (browser_file_upload) only under its
  // working directory or its output directory: the session's workspace.
  const cwd = existsSync('/workspace') ? '/workspace' : process.cwd();
  const child = spawn(bin, mcpServerArgs(cdpPort, MCP_PORT, dir), { cwd, detached: true, stdio: 'ignore' });
  child.on('error', () => {});
  child.unref();
  const until = Math.min(deadline, Date.now() + MCP_START_SECONDS * 1000);
  while (Date.now() < until) {
    if (await portOpen(MCP_PORT)) {
      return true;
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error('Playwright MCP did not start');
}

// mcpMessages reads a Streamable HTTP answer: one JSON message, or a
// stream of server-sent events whose data lines are messages.
export function mcpMessages(contentType, body) {
  if (!/text\/event-stream/i.test(contentType || '')) {
    return body.trim() ? [JSON.parse(body)] : [];
  }
  const out = [];
  for (const event of body.split(/\r?\n\r?\n/)) {
    const data = event.split(/\r?\n/).filter((l) => l.startsWith('data:')).map((l) => l.slice(5).replace(/^ /, '')).join('\n');
    if (data) {
      try {
        out.push(JSON.parse(data));
      } catch {
        // A line that is not a message is skipped.
      }
    }
  }
  return out;
}

async function mcpPost(session, message, deadline) {
  const headers = { 'content-type': 'application/json', accept: 'application/json, text/event-stream' };
  if (session) {
    headers['mcp-session-id'] = session.id;
    headers['mcp-protocol-version'] = session.protocol;
  }
  const res = await fetch(`http://127.0.0.1:${MCP_PORT}/mcp`, { method: 'POST', headers, body: JSON.stringify(message),
    signal: AbortSignal.timeout(Math.max(1000, deadline - Date.now())) });
  const body = await res.text();
  // A refusal (an unknown session is 404 "Session not found") is text.
  const messages = res.ok ? mcpMessages(res.headers.get('content-type'), body) : [];
  return { status: res.status, sessionID: res.headers.get('mcp-session-id'), messages };
}

function mcpAnswer(r, id) {
  const m = r.messages.find((x) => x.id === id);
  if (!m) {
    throw new Error(`Playwright MCP answered HTTP ${r.status} without a result`);
  }
  if (m.error) {
    throw new Error(`Playwright MCP: ${m.error.message || 'error'}`);
  }
  return m.result;
}

async function mcpOpenSession(deadline) {
  const r = await mcpPost(null, { jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: MCP_PROTOCOL,
    capabilities: {}, clientInfo: { name: 'gregale-browser', version: '1' } } }, deadline);
  const result = mcpAnswer(r, 1);
  if (!r.sessionID) {
    throw new Error('Playwright MCP gave no session');
  }
  const session = { id: r.sessionID, protocol: result.protocolVersion || MCP_PROTOCOL };
  await mcpPost(session, { jsonrpc: '2.0', method: 'notifications/initialized' }, deadline);
  const dir = stateDir();
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  writeFileSync(mcpSessionFile(dir), JSON.stringify(session), { mode: 0o600 });
  return session;
}

function mcpKeptSession() {
  try {
    const s = JSON.parse(readFileSync(mcpSessionFile(), 'utf8'));
    return typeof s.id === 'string' && typeof s.protocol === 'string' ? s : null;
  } catch {
    return null;
  }
}

// mcpCallTool calls tool on the kept session, opening a new one when there
// is none or the server no longer knows it.
async function mcpCallTool(tool, args, deadline) {
  let session = mcpKeptSession() || (await mcpOpenSession(deadline));
  const call = { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: tool, arguments: args } };
  let r = await mcpPost(session, call, deadline);
  if (r.status === 404 || r.status === 400) {
    session = await mcpOpenSession(deadline);
    r = await mcpPost(session, call, deadline);
  }
  return mcpAnswer(r, 2);
}

// mcpResult is a tool result as act prints it: its text, cut to maxChars,
// and how many images it left out.
export function mcpResult(tool, result, maxChars) {
  const content = Array.isArray(result?.content) ? result.content : [];
  const text = content.filter((c) => c.type === 'text' && typeof c.text === 'string').map((c) => c.text).join('\n');
  const chars = Array.from(text);
  const out = { tool, is_error: result?.isError === true, text: chars.slice(0, maxChars).join(''), truncated: chars.length > maxChars };
  const images = content.filter((c) => c.type === 'image').length;
  if (images > 0) {
    out.images_omitted = images;
  }
  return out;
}

// mcpImage is the first image of a tool result, decoded.
export function mcpImage(result) {
  const img = (Array.isArray(result?.content) ? result.content : []).find((c) => c.type === 'image' && typeof c.data === 'string');
  return img ? Buffer.from(img.data, 'base64') : null;
}

// mcpInlineSnapshot puts the page snapshot a call wrote into its text.
// Playwright MCP writes an action's snapshot to a page-*.yml file in its
// output directory and answers only a link to it; act empties that
// directory after each call, so the newest such file is this call's.
export function mcpInlineSnapshot(text, dir = stateDir(), max = 1 << 20) {
  if (!/- \[Snapshot\]\([^)]*\)/.test(text)) {
    return text;
  }
  let names = [];
  try {
    names = readdirSync(join(dir, 'mcp-output')).filter((n) => /^page-.*\.yml$/.test(n)).sort();
  } catch {
    return text;
  }
  if (names.length === 0) {
    return text;
  }
  const file = join(dir, 'mcp-output', names[names.length - 1]);
  let snapshot;
  try {
    snapshot = statSync(file).size <= max ? readFileSync(file, 'utf8') : '';
  } catch {
    return text;
  }
  return text.replace(/- \[Snapshot\]\([^)]*\)/, () => '```yaml\n' + snapshot.replace(/\n$/, '') + '\n```');
}

function clearMCPOutput(dir = stateDir()) {
  const out = join(dir, 'mcp-output');
  try {
    for (const name of readdirSync(out)) {
      rmSync(join(out, name), { recursive: true, force: true });
    }
  } catch {
    // Nothing written yet.
  }
}

export async function mcpAct(port, args, deadline) {
  const started = await ensureMCPServer(port, deadline);
  // Playwright's selected tab is not known here, so every tab is checked;
  // one that cannot be checked refuses (ADR-20261128180713 §4).
  if (PAYMENT_TYPING_TOOLS.has(args.tool) && !(await sessionPaymentFrames())) {
    const unchecked = new Error(`${args.tool} was refused: the browser's tabs could not be checked for payment frames; try again`);
    for (const page of (await pageTargets(port).catch(() => { throw unchecked; })).slice(0, 16)) {
      const ws = await connect(page).catch(() => null);
      if (!ws) {
        throw unchecked;
      }
      try {
        const problem = await mcpPaymentProblem(cdpSession(ws), args.tool, args.arguments);
        if (problem) {
          throw new Error(problem);
        }
      } finally {
        ws.close();
      }
    }
  }
  // What the tabs held before the call, too: a snapshot shows the page the
  // call acted on, which may have navigated away since.
  const payBefore = await mcpPaymentContext(port);
  const screenshot = args.tool === 'browser_take_screenshot';
  // ADR-20261208072512 §1: browser_take_screenshot's fullPage, nothing else.
  const callArgs = screenshot ? { type: 'jpeg', ...(args.arguments?.fullPage === true ? { fullPage: true } : {}) } : args.arguments;
  let result;
  let withheld = false;
  try {
    result = await (screenshot ? mcpCoveredCall(port, () => mcpCallTool(args.tool, callArgs, deadline), deadline, callArgs.fullPage ? 'page' : 'view') : mcpCallTool(args.tool, callArgs, deadline));
    if (!result) {
      withheld = true;
      result = { content: [{ type: 'text', text: 'No screenshot: card details on the page could not be covered. Try again once the page has settled.' }] };
    }
    const texts = (Array.isArray(result?.content) ? result.content : []).filter((c) => c.type === 'text' && typeof c.text === 'string');
    for (const c of texts) {
      c.text = mcpInlineSnapshot(c.text);
    }
    // Card details a person typed never reach the agent in text
    // (ADR-20261128180713 §4).
    if (texts.some((c) => c.text.includes('[ref='))) {
      const after = await mcpPaymentContext(port);
      const pay = { frames: payBefore.frames || after.frames, page: payBefore.page || after.page, all: payBefore.all || after.all };
      for (const c of texts) {
        c.text = redactPaymentSnapshot(c.text, pay);
      }
    }
  } finally {
    clearMCPOutput();
  }
  // Typed secrets go before the cut, which could leave part of one.
  for (const c of (Array.isArray(result?.content) ? result.content : [])) {
    if (c.type === 'text' && typeof c.text === 'string') {
      c.text = await withoutSecrets(c.text);
    }
  }
  const out = mcpResult(args.tool, result, args.maxChars);
  if (started) {
    out.started = true;
  }
  if (withheld) {
    out.screenshot_withheld = true;
  }
  if (screenshot) {
    const image = mcpImage(result);
    if (image && args.screenshot) {
      writeFileSync(args.screenshot, image, { mode: 0o600 });
      out.screenshot_bytes = image.length;
    }
    delete out.images_omitted;
  }
  // The page a person may need to look at: the most recently active one.
  const pages = await pageTargets(port).catch(() => []);
  if (pages.length > 0) {
    out.url = pages[0].url;
    const ws = await connect(pages[0]).catch(() => null);
    if (ws) {
      try {
        const cdp = cdpSession(ws);
        const challenge = await detectChallenge(async () => (await cdp.send('Runtime.evaluate', { expression: CHALLENGE_SIGNALS,
          returnByValue: true })).result.value);
        if (challenge) {
          out.challenge = challenge;
        }
      } finally {
        ws.close();
      }
    }
  }
  return out;
}

// ---- Live view and takeover (ADR-20261128180713 §1) ----------------------
//
// The live view is a page and a WebSocket on LIVE_PORT. Every viewer sees
// the active tab through CDP Page.startScreencast; a viewer in control mode
// may take control, and its mouse, wheel, keys and paste then reach the
// page through CDP Input. While a viewer holds control, act refuses (exit
// ACT_HUMAN_CONTROL). The gateway names a viewer's mode in
// Gregale-Preview-Mode after stripping every inbound gregale-* header; a
// request without it (inside the sandbox, or a token minted before modes)
// is control.

export const LIVE_PORT = Number(process.env.GREGALE_BROWSER_LIVE_PORT || RELAY_PORT + 1);
// ACT_HUMAN_CONTROL is act's exit code while a person holds control.
export const ACT_HUMAN_CONTROL = 75;
const LIVE_CONTROL_GRACE_MS = Number(process.env.GREGALE_BROWSER_CONTROL_GRACE_MS || 60_000);
const WS_GUID = '258EAFA5-E914-47DA-95CA-C5AB0DC85B11';
const LIVE_MESSAGE_MAX = 64 << 10;

// liveArgs reads start's live view flags: --live-viewers N, --live-fps N.
export function liveArgs(argv) {
  const out = { viewers: 5, fps: 10 };
  for (let i = 0; i < argv.length; i += 2) {
    const n = Number(argv[i + 1]);
    if (!Number.isInteger(n) || n < 0 || n > 60) {
      throw new Error(`gregale-browser: ${argv[i]} needs an integer 0-60`);
    }
    if (argv[i] === '--live-viewers') {
      out.viewers = n;
    } else if (argv[i] === '--live-fps') {
      out.fps = Math.max(1, n);
    } else {
      throw new Error(`gregale-browser: unknown flag ${argv[i]}`);
    }
  }
  return out;
}

// controlFile is where the live view records who holds control, for act.
function controlFile(dir = stateDir()) {
  return join(dir, 'control.json');
}

// liveMode is a live view connection's mode from the Gregale-Preview-Mode
// header the gateway sets from the preview token, or null without it. A
// web page cannot set that header on a WebSocket handshake, so a page the
// session's browser loads gets nothing from 127.0.0.1; anything but
// control is view.
export function liveMode(headers) {
  const mode = headers['gregale-preview-mode'];
  if (typeof mode !== 'string' || mode === '') {
    return null;
  }
  return mode === 'control' ? 'control' : 'view';
}

// mayTakeControl reports whether a control-mode viewer may take control:
// nobody holds it, the viewer does, or its holder left (until is set) and
// the grace keeps it only from the agent. A person who reloads the live
// page reconnects as a new viewer and takes it straight back.
export function mayTakeControl(control, viewerID) {
  return !control || control.holder === viewerID || !!control.until;
}

// heldControl reports whether a person holds control: a holder recorded by
// a live view server that is still running, inside its grace after the
// holder left.
export function heldControl(dir = stateDir(), now = Date.now(), alive = pidAlive) {
  let c;
  try {
    c = JSON.parse(readFileSync(controlFile(dir), 'utf8'));
  } catch {
    return false;
  }
  if (!c || !c.holder || !alive(c.pid)) {
    return false;
  }
  return !c.until || now < c.until;
}

// ---- A run's wait for a person (ADR-20261223230500 §4) ----------------------
//
// act help_status --arm opens a help request (help.json); the live view ends
// it when the person hands control back (help-ended.json). act help_status
// prints {pending, controlled, ended} like the desktop's help-status.

// HELP_HOLD_MS is api.SandboxDesktopHelpHoldSec.
export const HELP_HOLD_MS = 1800 * 1000;

function writeHelpFile(dir, name, body) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const path = join(dir, name);
  const tmp = `${path}.${process.pid}`;
  writeFileSync(tmp, JSON.stringify(body), { mode: 0o600 });
  renameSync(tmp, path);
}

function readHelpFile(dir, name) {
  try {
    return JSON.parse(readFileSync(join(dir, name), 'utf8'));
  } catch {
    return null;
  }
}

export function armHelp(dir = stateDir(), now = Date.now()) {
  rmSync(join(dir, 'help-ended.json'), { force: true });
  writeHelpFile(dir, 'help.json', { since: now });
}

// helpHandedBack ends the open help request, if there is one.
export function helpHandedBack(dir = stateDir()) {
  if (!existsSync(join(dir, 'help.json'))) {
    return;
  }
  try {
    writeHelpFile(dir, 'help-ended.json', { ended: 'handed_back' });
    rmSync(join(dir, 'help.json'), { force: true });
  } catch {
    // The run's wait then ends as expired.
  }
}

export function helpStatus(dir = stateDir(), now = Date.now(), controlled = heldControl(dir, now)) {
  if (readHelpFile(dir, 'help-ended.json')?.ended === 'handed_back') {
    return { pending: false, controlled, ended: 'handed_back' };
  }
  const asked = readHelpFile(dir, 'help.json');
  if (!asked || now - Number(asked.since || 0) > HELP_HOLD_MS) {
    return { pending: false, controlled, ended: 'expired' };
  }
  return { pending: true, controlled };
}

function helpStatusMain(argv) {
  if (argv.length > 1 || (argv.length === 1 && argv[0] !== '--arm')) {
    throw new Error('usage: gregale-browser act help_status [--arm]');
  }
  if (argv[0] === '--arm') {
    armHelp();
  }
  process.stdout.write(JSON.stringify(helpStatus()) + '\n');
}

function pidAlive(pid) {
  if (!Number.isInteger(pid) || pid < 1) {
    return false;
  }
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return err.code === 'EPERM';
  }
}

function writeControl(c, dir = stateDir()) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  if (!c) {
    rmSync(controlFile(dir), { force: true });
    return;
  }
  const tmp = `${controlFile(dir)}.${process.pid}`;
  writeFileSync(tmp, JSON.stringify({ ...c, pid: process.pid }), { mode: 0o600 });
  renameSync(tmp, controlFile(dir));
}

// wsAccept is the Sec-WebSocket-Accept for a key (RFC 6455 §4.2.2).
export function wsAccept(key) {
  return createHash('sha1').update(key + WS_GUID).digest('base64');
}

// wsFrame encodes one unmasked server frame.
export function wsFrame(opcode, payload) {
  const body = Buffer.isBuffer(payload) ? payload : Buffer.from(payload, 'utf8');
  let head;
  if (body.length < 126) {
    head = Buffer.from([0x80 | opcode, body.length]);
  } else if (body.length < 65536) {
    head = Buffer.alloc(4);
    head[0] = 0x80 | opcode;
    head[1] = 126;
    head.writeUInt16BE(body.length, 2);
  } else {
    head = Buffer.alloc(10);
    head[0] = 0x80 | opcode;
    head[1] = 127;
    head.writeBigUInt64BE(BigInt(body.length), 2);
  }
  return Buffer.concat([head, body]);
}

// wsReader parses masked client frames from a byte stream and calls
// onMessage(opcode, payload) for each whole message. A frame over max, an
// unmasked one or a fragmented one is an error.
export function wsReader(onMessage, max = LIVE_MESSAGE_MAX) {
  let buf = Buffer.alloc(0);
  return (chunk) => {
    buf = Buffer.concat([buf, chunk]);
    for (;;) {
      if (buf.length < 2) {
        return;
      }
      const fin = (buf[0] & 0x80) !== 0;
      const opcode = buf[0] & 0x0f;
      const masked = (buf[1] & 0x80) !== 0;
      let len = buf[1] & 0x7f;
      let at = 2;
      if (len === 126) {
        if (buf.length < 4) {
          return;
        }
        len = buf.readUInt16BE(2);
        at = 4;
      } else if (len === 127) {
        if (buf.length < 10) {
          return;
        }
        const big = buf.readBigUInt64BE(2);
        if (big > BigInt(max)) {
          throw new Error('live view: message too large');
        }
        len = Number(big);
        at = 10;
      }
      if (!fin || !masked) {
        throw new Error('live view: clients send whole, masked frames');
      }
      if (len > max) {
        throw new Error('live view: message too large');
      }
      if (buf.length < at + 4 + len) {
        return;
      }
      const mask = buf.subarray(at, at + 4);
      const payload = Buffer.from(buf.subarray(at + 4, at + 4 + len));
      for (let i = 0; i < payload.length; i++) {
        payload[i] ^= mask[i & 3];
      }
      buf = buf.subarray(at + 4 + len);
      onMessage(opcode, payload);
    }
  };
}

// LIVE_KEYS are the non-text keys a viewer may press, with their CDP codes.
const LIVE_KEYS = {
  ...Object.fromEntries(Object.entries(ACT_KEYS).map(([k, v]) => [k, v.windowsVirtualKeyCode])),
  Delete: 46, Shift: 16, Control: 17, Alt: 18, Meta: 91, Space: 32,
};

// liveInput turns one viewer message into the CDP commands that act it out
// on the page, or null for a message that is not input. Only these shapes
// pass; numbers are clamped to the viewport.
export function liveInput(msg, viewport = sessionViewport()) {
  const num = (v, lo, hi) => (Number.isFinite(v) ? Math.min(hi, Math.max(lo, v)) : lo);
  const x = num(msg.x, 0, viewport.width);
  const y = num(msg.y, 0, viewport.height);
  const modifiers = num(msg.modifiers, 0, 15) | 0;
  switch (msg.type) {
    case 'mouse': {
      const type = { down: 'mousePressed', up: 'mouseReleased', move: 'mouseMoved' }[msg.event];
      if (!type) {
        return null;
      }
      const button = ['left', 'middle', 'right'].includes(msg.button) ? msg.button : 'left';
      return [['Input.dispatchMouseEvent', { type, x, y, modifiers, button: type === 'mouseMoved' ? 'none' : button,
        clickCount: type === 'mouseMoved' ? 0 : num(msg.clicks, 1, 3) | 0 }]];
    }
    case 'wheel':
      return [['Input.dispatchMouseEvent', { type: 'mouseWheel', x, y, modifiers, deltaX: num(msg.dx, -5000, 5000), deltaY: num(msg.dy, -5000, 5000) }]];
    case 'key': {
      if (msg.event !== 'down' && msg.event !== 'up') {
        return null;
      }
      const text = typeof msg.text === 'string' && Array.from(msg.text).length === 1 ? msg.text : '';
      const key = typeof msg.key === 'string' ? msg.key.slice(0, 32) : '';
      const code = typeof msg.code === 'string' ? msg.code.slice(0, 32) : '';
      const vk = LIVE_KEYS[key] || (text ? text.toUpperCase().charCodeAt(0) : 0);
      if (!text && !LIVE_KEYS[key]) {
        return null;
      }
      if (msg.event === 'up') {
        return [['Input.dispatchKeyEvent', { type: 'keyUp', key, code, modifiers, windowsVirtualKeyCode: vk }]];
      }
      const enter = key === 'Enter' ? '\r' : '';
      return [['Input.dispatchKeyEvent', { type: text || enter ? 'keyDown' : 'rawKeyDown', key, code, modifiers, windowsVirtualKeyCode: vk,
        text: text || enter || undefined }]];
    }
    case 'paste': {
      const text = typeof msg.text === 'string' ? Array.from(msg.text).slice(0, 8192).join('') : '';
      return text ? [['Input.insertText', { text }]] : null;
    }
    default:
      return null;
  }
}

// liveServer serves the live view on LIVE_PORT until the process ends.
export function liveServer(port, { viewers: maxViewers, fps, dialogs = null }) {
  const viewers = new Map();
  let nextID = 0;
  let control = null; // { holder, since, until? }
  let releaseTimer;
  let cast = null; // { target, ws, cdp, viewport }
  let lastFrame = 0;
  let tabsSeen = '';

  const send = (v, obj) => {
    if (!v.socket.destroyed) {
      v.socket.write(wsFrame(0x1, JSON.stringify(obj)));
    }
  };
  // showDialog tells every viewer about the active tab's open dialog
  // (ADR-20261206152828 §5); only the person in control may answer it.
  const showDialog = () => {
    if (!dialogs) {
      return;
    }
    const d = dialogs.openOn(readTabs().active);
    for (const v of viewers.values()) {
      send(v, { type: 'dialog', dialog: d ? dialogView(d) : null });
    }
  };
  if (dialogs) {
    dialogs.subscribe(showDialog);
  }
  const announce = () => {
    for (const v of viewers.values()) {
      send(v, { type: 'control', mode: v.mode, holder: control ? (control.holder === v.id ? 'you' : 'someone') : null });
    }
    showDialog();
  };
  const setControl = (c) => {
    clearTimeout(releaseTimer);
    const had = !!control;
    control = c;
    writeControl(c);
    if (had && !c) {
      // A person handing back is when a login has just happened: the
      // session's profile is saved on it (ADR-20261128180713 §2).
      try {
        mkdirSync(stateDir(), { recursive: true, mode: 0o700 });
        writeFileSync(join(stateDir(), 'handback'), String(Date.now()), { mode: 0o600 });
      } catch {
        // The marker is a hint.
      }
      helpHandedBack();
      // Dialogs left open for the person get the session's policy now.
      if (dialogs) {
        dialogs.released();
      }
    }
    announce();
  };

  const stopCast = () => {
    if (cast) {
      cast.ws.close();
      cast = null;
    }
  };
  // follow keeps the screencast on the active tab while anyone watches.
  const follow = async () => {
    if (viewers.size === 0) {
      stopCast();
      return;
    }
    let synced;
    try {
      synced = await syncTabs(CDP_PORT);
    } catch {
      return;
    }
    const tabs = tabsView(synced.state, synced.pages);
    const key = JSON.stringify(tabs);
    if (key !== tabsSeen) {
      tabsSeen = key;
      for (const v of viewers.values()) {
        send(v, { type: 'tabs', tabs });
      }
    }
    const active = synced.pages.find((p) => p.id === synced.state.active);
    if (!active || (cast && cast.target === active.id)) {
      return;
    }
    showDialog();
    stopCast();
    const ws = await connect(active).catch(() => null);
    if (!ws) {
      return;
    }
    const cdp = cdpSession(ws);
    cast = { target: active.id, ws, cdp, viewport: sessionViewport() };
    const mine = cast;
    cdp.on('Page.screencastFrame', (p) => {
      if (cast !== mine) {
        return;
      }
      const m = p.metadata || {};
      mine.viewport = { width: m.deviceWidth || mine.viewport.width, height: m.deviceHeight || mine.viewport.height };
      const now = Date.now();
      const wait = Math.max(0, lastFrame + 1000 / fps - now);
      // Acknowledging late is how the screencast is throttled to fps.
      setTimeout(() => cdp.send('Page.screencastFrameAck', { sessionId: p.sessionId }).catch(() => {}), wait);
      lastFrame = now + wait;
      for (const v of viewers.values()) {
        send(v, { type: 'frame', data: p.data, width: mine.viewport.width, height: mine.viewport.height });
      }
    });
    ws.addEventListener('close', () => {
      if (cast === mine) {
        cast = null;
      }
    });
    await cdp.send('Page.enable').catch(() => {});
    await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 60, maxWidth: 1280, maxHeight: 800, everyNthFrame: 1 }).catch(() => {});
  };
  const followTimer = setInterval(() => follow().catch(() => {}), 1000);
  followTimer.unref();

  const onMessage = (v, msg) => {
    switch (msg.type) {
      case 'take':
        if (v.mode !== 'control') {
          return;
        }
        if (mayTakeControl(control, v.id)) {
          setControl({ holder: v.id, since: Date.now() });
        }
        return;
      case 'release':
        if (control && control.holder === v.id) {
          setControl(null);
        }
        return;
      case 'tab': {
        if (!control || control.holder !== v.id) {
          return;
        }
        const s = readTabs();
        const id = s.order[Number(msg.tab) - 1];
        if (id) {
          writeTabs({ order: s.order, active: id });
          cdpJSON(CDP_PORT, 'GET', `/json/activate/${id}`).catch(() => {});
          follow().catch(() => {});
          showDialog();
        }
        return;
      }
      case 'dialog': {
        if (!dialogs || !control || control.holder !== v.id) {
          return;
        }
        const accept = msg.accept === true;
        const text = accept && typeof msg.text === 'string' ? [...msg.text].slice(0, DIALOG_TEXT_MAX).join('') : undefined;
        dialogs.answer(readTabs().active, accept, text, 'person');
        return;
      }
      default: {
        if (!control || control.holder !== v.id || !cast) {
          return;
        }
        const cmds = liveInput(msg, cast.viewport);
        for (const [method, params] of cmds || []) {
          cast.cdp.send(method, params).catch(() => {});
        }
      }
    }
  };

  const server = http.createServer((req, res) => {
    if (req.method !== 'GET' || (req.url !== '/' && !req.url.startsWith('/?'))) {
      res.writeHead(404, { 'content-type': 'text/plain' });
      res.end('not found\n');
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store', 'x-content-type-options': 'nosniff',
      'x-frame-options': 'DENY', 'referrer-policy': 'no-referrer',
      'content-security-policy': "default-src 'none'; img-src data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'" });
    res.end(LIVE_PAGE);
  });
  server.on('upgrade', (req, socket) => {
    const key = req.headers['sec-websocket-key'];
    if (req.url !== '/ws' || typeof key !== 'string' || (req.headers.upgrade || '').toLowerCase() !== 'websocket') {
      socket.end('HTTP/1.1 400 Bad Request\r\n\r\n');
      return;
    }
    if (viewers.size >= maxViewers) {
      socket.end('HTTP/1.1 429 Too Many Requests\r\ncontent-type: text/plain\r\n\r\nthe session has its most live viewers\n');
      return;
    }
    const mode = liveMode(req.headers);
    if (!mode) {
      // Not through the gateway: a page the session's own browser loaded
      // must neither watch nor control (ADR-20261128180713 §1).
      socket.end('HTTP/1.1 403 Forbidden\r\ncontent-type: text/plain\r\n\r\nthe live view is reached through its preview link\n');
      return;
    }
    socket.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${wsAccept(key)}\r\n\r\n`);
    const v = { id: ++nextID, socket, mode };
    viewers.set(v.id, v);
    const read = wsReader((opcode, payload) => {
      if (opcode === 0x8) {
        socket.end(wsFrame(0x8, Buffer.alloc(0)));
        return;
      }
      if (opcode === 0x9) {
        socket.write(wsFrame(0xa, payload));
        return;
      }
      if (opcode !== 0x1) {
        return;
      }
      let msg;
      try {
        msg = JSON.parse(payload.toString('utf8'));
      } catch {
        return;
      }
      if (msg && typeof msg === 'object') {
        onMessage(v, msg);
      }
    });
    socket.on('data', (chunk) => {
      try {
        read(chunk);
      } catch {
        socket.destroy();
      }
    });
    const gone = () => {
      if (!viewers.delete(v.id)) {
        return;
      }
      if (control && control.holder === v.id) {
        // The holder keeps control for the grace, so a reload does not
        // hand the page back to the agent mid-login.
        control = { ...control, until: Date.now() + LIVE_CONTROL_GRACE_MS };
        writeControl(control);
        releaseTimer = setTimeout(() => setControl(null), LIVE_CONTROL_GRACE_MS);
        releaseTimer.unref();
      }
      if (viewers.size === 0) {
        stopCast();
      }
    };
    socket.on('close', gone);
    socket.on('error', gone);
    send(v, { type: 'hello', mode });
    tabsSeen = '';
    announce();
    follow().catch(() => {});
  });
  writeControl(null);
  server.listen(port, '127.0.0.1');
  return server;
}

export const LIVE_PAGE = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Live browser</title>
<style>
:root{--bg:#f6f6f4;--fg:#1d1d1b;--muted:#6b6b66;--line:#dcdcd6;--accent:#1f5fbf;--warn:#a15c00}
@media (prefers-color-scheme:dark){:root{--bg:#161615;--fg:#ececea;--muted:#9a9a94;--line:#33332f;--accent:#7aa7ff;--warn:#f0b35a}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:14px/1.4 system-ui,sans-serif}
header{display:flex;gap:12px;align-items:center;padding:8px 16px;border-bottom:1px solid var(--line);flex-wrap:wrap}
#url{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--muted)}
#status{font-weight:600}#status.you{color:var(--accent)}#status.someone{color:var(--warn)}
button{font:inherit;padding:6px 12px;border:1px solid var(--line);border-radius:6px;background:transparent;color:var(--fg);cursor:pointer}
button[hidden]{display:none}#tabs{display:flex;gap:6px;padding:6px 16px;overflow-x:auto;border-bottom:1px solid var(--line)}
#tabs button{max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:12px}#tabs button.active{border-color:var(--accent)}
main{padding:16px;display:flex;justify-content:center}#screen{max-width:100%;height:auto;border:1px solid var(--line);background:#fff;outline:none}
#screen.control{cursor:default;box-shadow:0 0 0 2px var(--accent)}#note{padding:0 16px;color:var(--muted)}
#dialog{margin:8px 16px;padding:12px;border:1px solid var(--warn);border-radius:6px;display:flex;gap:8px;align-items:center;flex-wrap:wrap}
#dialog[hidden]{display:none}#dmsg{flex:1 1 100%;margin:0;white-space:pre-wrap}#dtext{font:inherit;padding:6px;flex:1;min-width:160px}
</style></head><body>
<header><span id="status">Connecting…</span><span id="url"></span>
<button id="take" hidden>Take control</button><button id="release" hidden>Hand back</button></header>
<nav id="tabs"></nav><p id="note"></p>
<div id="dialog" role="alertdialog" aria-labelledby="dmsg" hidden><p id="dmsg"></p><input id="dtext" aria-label="Answer" hidden>
<button id="dok" hidden>OK</button><button id="dcancel" hidden>Cancel</button></div>
<main><img id="screen" alt="The session's browser" tabindex="0" width="1280" height="800"></main>
<script>
const $=(id)=>document.getElementById(id);const screen=$('screen');let ws,mode='view',holder=null,size={width:1280,height:800},dialog=null;
const showDialog=()=>{const d=dialog,box=$('dialog');box.hidden=!d;if(!d)return;const you=holder==='you';
const kind={alert:'an alert',confirm:'a question',prompt:'a question with an answer box',beforeunload:'a "Leave site?" question'}[d.type]||'a dialog';
$('dmsg').textContent='The page is showing '+kind+': '+d.message+(you?'':'\\nThe person in control answers it.');
$('dok').hidden=!you;$('dcancel').hidden=!you||d.type==='alert';$('dok').textContent=d.type==='beforeunload'?'Leave':'OK';
$('dcancel').textContent=d.type==='beforeunload'?'Stay':'Cancel';const t=$('dtext');const ask=you&&d.type==='prompt';
if(ask&&t.hidden){t.value=d.default_prompt||'';}t.hidden=!ask;};
const status=()=>{const you=holder==='you';$('status').textContent=you?'You have control':holder==='someone'?'Someone else has control':'Watching';
$('status').className=holder||'';$('take').hidden=mode!=='control'||you;$('release').hidden=!you;screen.className=you?'control':'';
$('note').textContent=you?'Your clicks and keys go to the page. The agent\\'s actions are refused until you hand back.':mode==='control'?'Take control to log in or fix something; the agent\\'s actions are refused while you hold it.':'This link only watches.';};
const sendj=(m)=>ws&&ws.readyState===1&&ws.send(JSON.stringify(m));
const at=(e)=>{const r=screen.getBoundingClientRect();return{x:(e.clientX-r.left)*size.width/r.width,y:(e.clientY-r.top)*size.height/r.height};};
const mods=(e)=>(e.altKey?1:0)|(e.ctrlKey?2:0)|(e.metaKey?4:0)|(e.shiftKey?8:0);
const btn=(e)=>['left','middle','right'][e.button]||'left';
function open(){ws=new WebSocket((location.protocol==='https:'?'wss://':'ws://')+location.host+'/ws');
ws.onmessage=(ev)=>{const m=JSON.parse(ev.data);if(m.type==='hello'){mode=m.mode;}else if(m.type==='control'){mode=m.mode;holder=m.holder;}
else if(m.type==='dialog'){dialog=m.dialog;}
else if(m.type==='frame'){screen.src='data:image/jpeg;base64,'+m.data;if(m.width!==size.width||m.height!==size.height){screen.width=m.width;screen.height=m.height;}size={width:m.width,height:m.height};}
else if(m.type==='tabs'){const n=$('tabs');n.replaceChildren(...m.tabs.map((t)=>{const b=document.createElement('button');b.textContent=t.title||t.url||('Tab '+t.tab);
b.title=t.url;if(t.active){b.className='active';$('url').textContent=t.url;}b.onclick=()=>sendj({type:'tab',tab:t.tab});return b;}));}status();showDialog();};
ws.onclose=()=>{$('status').textContent='Disconnected; reconnecting…';setTimeout(open,2000);};}
$('take').onclick=()=>sendj({type:'take'});$('release').onclick=()=>sendj({type:'release'});
$('dok').onclick=()=>sendj({type:'dialog',accept:true,text:dialog&&dialog.type==='prompt'?$('dtext').value:undefined});
$('dcancel').onclick=()=>sendj({type:'dialog',accept:false});
screen.addEventListener('mousedown',(e)=>{e.preventDefault();screen.focus();sendj({type:'mouse',event:'down',...at(e),button:btn(e),clicks:e.detail||1,modifiers:mods(e)});});
screen.addEventListener('mouseup',(e)=>sendj({type:'mouse',event:'up',...at(e),button:btn(e),clicks:e.detail||1,modifiers:mods(e)}));
let lastMove=0;screen.addEventListener('mousemove',(e)=>{const n=Date.now();if(n-lastMove>50){lastMove=n;sendj({type:'mouse',event:'move',...at(e),modifiers:mods(e)});}});
screen.addEventListener('wheel',(e)=>{e.preventDefault();sendj({type:'wheel',...at(e),dx:e.deltaX,dy:e.deltaY,modifiers:mods(e)});},{passive:false});
screen.addEventListener('contextmenu',(e)=>e.preventDefault());
const key=(ev)=>(e)=>{if(holder!=='you')return;if((e.metaKey||e.ctrlKey)&&e.key==='v')return;e.preventDefault();
sendj({type:'key',event:ev,key:e.key===' '?'Space':e.key,code:e.code,text:e.key.length===1?e.key:'',modifiers:mods(e)});};
screen.addEventListener('keydown',key('down'));screen.addEventListener('keyup',key('up'));
document.addEventListener('paste',(e)=>{if(holder!=='you')return;e.preventDefault();sendj({type:'paste',text:e.clipboardData.getData('text')});});
open();status();
</script></body></html>
`;

// actMain runs a browser action on the session's running Chromium. A
// failure prints its reason on stdout, which is what the action returns,
// and exits 1.
async function actMain(argv) {
  let timer;
  let code = 0;
  let began = false;
  let actionId;
  try {
    const args = actArgs(argv);
    const deadline = Date.now() + args.timeout * 1000 - 1000;
    actionId = args.actionId;
    if (args.kind === 'type_secret') {
      args.value = readSecret();
    }
    if (!(await waitFor(CDP_PORT, 2))) {
      throw new Error('the session browser is not running');
    }
    if (heldControl()) {
      console.log('a person is controlling this browser in its live view; take a snapshot after they hand back');
      process.exit(ACT_HUMAN_CONTROL);
    }
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`gregale-browser act ${args.kind}: no answer within ${args.timeout} s`)), args.timeout * 1000);
    });
    // The dialogs the action saw are those logged after this
    // (ADR-20261206152828 §4); a guest started before dialogs has none.
    const dialogs = dialogClient();
    const since = await dialogs.last().catch(() => null);
    if (since === null && args.dialog) {
      throw new Error("this session's browser predates dialog answers; create a new session");
    }
    recordEvent('action', { action_id: args.actionId, kind: args.kind });
    began = true;
    const page = await Promise.race([args.kind === 'mcp' ? mcpAct(CDP_PORT, args, deadline)
      : actOn(CDP_PORT, args, since === null ? null : dialogs), late]);
    if (since !== null) {
      const seen = reportedDialogs(withTabNumbers({ entries: await dialogs.since(since).catch(() => []) }).entries, page.dialog_open);
      if (seen.length > 0) {
        page.dialogs = seen;
      }
    }
    if (page.challenge) {
      recordEvent('challenge', { action_id: args.actionId, url: await withoutSecrets(page.url), ...page.challenge });
    }
    const downloads = await actionDownloads(deadline);
    if (downloads.length > 0) {
      page.downloads = downloads;
    }
    await printAnswer(page);
  } catch (err) {
    await printFailure(err);
    code = 1;
  } finally {
    clearTimeout(timer);
  }
  if (began) {
    recordEvent('action_end', { action_id: actionId, exit_code: code });
  }
  exitAfterFlush(code);
}

// --- Session recording (ADR-20261201081510) ---------------------------------
//
// The recording area holds:
//   config.json        what record-on asked for; its presence turns recording on
//   state.json         the next segment number, bytes written, truncated
//   events.jsonl       timeline lines not yet in a segment (act appends too)
//   current/           the open segment's frames, <ms>.jpg
//   segments/NNNNNN/   closed segments: frames, events.jsonl, meta.json
//   flush              recording-take --final asks for the open segment
// vmmd archives a closed segment (sandboxproto.AreaBrowserRecording) and
// then removes it with recording-ack.

export const RECORDING_SEGMENT_MAX_BYTES = 4 << 20;

// recordingArea is where a recording's segments are written.
export function recordingArea() {
  return process.env.GREGALE_BROWSER_RECORDING_AREA || '/run/faas/browser-recording';
}

// recordArgs reads record-on's flags: --max-mb N, --fps N, --segment-sec N.
export function recordArgs(argv) {
  const out = { maxMB: 100, fps: 2, segmentSec: 10, firstSegment: 1, offsetMs: 0 };
  // --max-bytes (what the recording may still store; 0 keeps the action
  // log only) wins over --max-mb. A session that boots a new VM into a
  // recording it already has continues it: --first-segment numbers its next
  // segment and --offset-ms continues its clock.
  const bounds = { '--max-mb': [1, 4096, 'maxMB'], '--max-bytes': [0, 4096 * 1024 * 1024, 'maxBytes'], '--fps': [1, 10, 'fps'],
    '--segment-sec': [1, 60, 'segmentSec'], '--first-segment': [1, 999_999, 'firstSegment'],
    '--offset-ms': [0, 3650 * 86_400_000, 'offsetMs'] };
  for (let i = 0; i < argv.length; i += 2) {
    const b = bounds[argv[i]];
    if (!b) {
      throw new Error(`gregale-browser record-on: unknown flag ${argv[i]}`);
    }
    const n = Number(argv[i + 1]);
    if (!Number.isInteger(n) || n < b[0] || n > b[1]) {
      throw new Error(`gregale-browser record-on: ${argv[i]} needs an integer ${b[0]}-${b[1]}`);
    }
    out[b[2]] = n;
  }
  return out;
}

// segmentName is a segment's directory name: its number, six digits.
export function segmentName(n) {
  return String(n).padStart(6, '0');
}

function readJSON(path, fallback) {
  try {
    return JSON.parse(readFileSync(path, 'utf8'));
  } catch {
    return fallback;
  }
}

function writeJSONAtomic(path, v) {
  const tmp = `${path}.${process.pid}`;
  writeFileSync(tmp, JSON.stringify(v), { mode: 0o600 });
  renameSync(tmp, path);
}

// recordOn turns recording on: it writes config.json once, so a session
// restored from a capture keeps its recording's clock and settings.
export function recordOn(opts, area = recordingArea(), now = Date.now()) {
  if (!existsSync(area)) {
    throw new Error('this guest has no browser recording area');
  }
  const path = join(area, 'config.json');
  const have = readJSON(path, null);
  if (have) {
    return have;
  }
  const maxBytes = opts.maxBytes ?? opts.maxMB * 1024 * 1024;
  const cfg = { max_bytes: maxBytes, fps: opts.fps, segment_ms: opts.segmentSec * 1000, started_at: now - (opts.offsetMs || 0) };
  writeJSONAtomic(join(area, 'state.json'), { next: opts.firstSegment || 1, bytes: 0, truncated: maxBytes === 0 });
  writeJSONAtomic(path, cfg);
  return cfg;
}

// recordingConfig reads config.json, or null while recording is off.
export function recordingConfig(area = recordingArea()) {
  const c = readJSON(join(area, 'config.json'), null);
  if (!c || !Number.isInteger(c.started_at) || !(c.max_bytes >= 0) || !(c.fps > 0) || !(c.segment_ms > 0)) {
    return null;
  }
  return c;
}

// scrubTimeline takes typed secrets out of the timeline; start sets it.
let scrubTimeline = (fields) => fields;

// recordEvent appends one timeline line, stamped with milliseconds since
// the recording started. It does nothing while recording is off; a failure
// to write loses the line, never the action.
export function recordEvent(type, fields = {}, area = recordingArea(), now = Date.now()) {
  const cfg = recordingConfig(area);
  if (!cfg) {
    return;
  }
  try {
    appendFileSync(join(area, 'events.jsonl'), JSON.stringify({ t: Math.max(0, now - cfg.started_at), type, ...scrubTimeline(fields) }) + '\n', { mode: 0o600 });
  } catch {
    // The timeline is best effort.
  }
}

// Recorder writes a recording's frames and closes its segments. Its clock
// and control check are injected so tests drive it.
export class Recorder {
  constructor(area = recordingArea(), { now = Date.now, humanControl = () => heldControl() } = {}) {
    this.area = area;
    this.now = now;
    this.humanControl = humanControl;
    this.cfg = recordingConfig(area);
    const s = readJSON(join(area, 'state.json'), {});
    this.next = Number.isInteger(s.next) && s.next > 0 ? s.next : 1;
    this.bytes = Number.isInteger(s.bytes) && s.bytes >= 0 ? s.bytes : 0;
    this.truncated = s.truncated === true;
    this.paused = false;
    this.lastFrameAt = -Infinity;
    this.lastHash = '';
    this.openedAt = this.cfg ? this.t() : 0;
    this.openBytes = 0;
    this.openFrames = 0;
    mkdirSync(join(area, 'current'), { recursive: true, mode: 0o700 });
    mkdirSync(join(area, 'segments'), { recursive: true, mode: 0o700 });
  }

  t() {
    return Math.max(0, this.now() - this.cfg.started_at);
  }

  saveState() {
    writeJSONAtomic(join(this.area, 'state.json'), { next: this.next, bytes: this.bytes, truncated: this.truncated });
  }

  // pause records, once, that a person took control.
  pause() {
    if (!this.paused) {
      this.paused = true;
      recordEvent('paused', { reason: 'human_control' }, this.area, this.now());
    }
  }

  // wait is how many milliseconds too soon a frame would come now.
  wait() {
    return Math.max(0, this.lastFrameAt + 1000 / this.cfg.fps - this.t());
  }

  // frame writes one screencast frame (base64 JPEG) unless a person holds
  // control, the recording is past its size, it comes sooner than fps
  // allows (unless fresh), or it repeats the last frame. It reports whether it was kept.
  frame(data, { fresh = false } = {}) {
    const t = this.t();
    if (this.humanControl()) {
      this.pause();
      return false;
    }
    if (this.paused) {
      this.paused = false;
      recordEvent('resumed', {}, this.area, this.now());
    }
    if (this.truncated || (!fresh && this.wait() > 0)) {
      return false;
    }
    const hash = createHash('sha256').update(data).digest('hex');
    if (hash === this.lastHash) {
      return false;
    }
    const body = Buffer.from(data, 'base64');
    if (this.bytes + body.length > this.cfg.max_bytes) {
      this.truncated = true;
      this.saveState();
      recordEvent('truncated', { reason: 'max_bytes', bytes: this.bytes }, this.area, this.now());
      return false;
    }
    writeFileSync(join(this.area, 'current', `${String(t).padStart(10, '0')}.jpg`), body, { mode: 0o600 });
    this.lastFrameAt = t;
    this.lastHash = hash;
    this.bytes += body.length;
    this.openBytes += body.length;
    this.openFrames++;
    return true;
  }

  // tick closes the open segment when it is old or large enough, or when
  // recording-take --final asked (the flush file); a segment with neither
  // frames nor events is not closed.
  tick() {
    const flush = existsSync(join(this.area, 'flush'));
    const t = this.t();
    if (flush || t - this.openedAt >= this.cfg.segment_ms || this.openBytes >= RECORDING_SEGMENT_MAX_BYTES) {
      this.close(t);
    }
    if (flush) {
      rmSync(join(this.area, 'flush'), { force: true });
    }
  }

  close(t = this.t()) {
    const events = join(this.area, 'events.jsonl');
    const hasEvents = existsSync(events) && statSync(events).size > 0;
    if (this.openFrames === 0 && !hasEvents) {
      this.openedAt = t;
      return null;
    }
    const n = this.next;
    const dir = join(this.area, 'segments', segmentName(n));
    renameSync(join(this.area, 'current'), dir);
    if (hasEvents) {
      renameSync(events, join(dir, 'events.jsonl'));
    }
    const meta = { n, start_ms: this.openedAt, end_ms: t, frames: this.openFrames, bytes: this.openBytes, truncated: this.truncated };
    writeFileSync(join(dir, 'meta.json'), JSON.stringify(meta), { mode: 0o600 });
    mkdirSync(join(this.area, 'current'), { recursive: true, mode: 0o700 });
    this.next = n + 1;
    this.openedAt = t;
    this.openBytes = 0;
    this.openFrames = 0;
    this.saveState();
    return meta;
  }
}

// closedSegments lists the closed segments' meta, oldest first.
export function closedSegments(area = recordingArea()) {
  let names = [];
  try {
    names = readdirSync(join(area, 'segments')).filter((n) => /^\d{6}$/.test(n)).sort();
  } catch {
    return [];
  }
  return names.map((n) => readJSON(join(area, 'segments', n, 'meta.json'), null)).filter((m) => m && Number.isInteger(m.n));
}

// recordingTake prints the closed segments for vmmd to archive. With
// --final it first asks the recorder to close the open segment and waits
// for it, up to waitMs.
async function recordingTake(argv, area = recordingArea(), waitMs = 5000) {
  const cfg = recordingConfig(area);
  if (!cfg) {
    console.log(JSON.stringify({ recording: false, segments: [] }));
    return;
  }
  if (argv.includes('--final')) {
    writeFileSync(join(area, 'flush'), '', { mode: 0o600 });
    const until = Date.now() + waitMs;
    while (existsSync(join(area, 'flush')) && Date.now() < until) {
      await new Promise((r) => setTimeout(r, 100));
    }
  }
  const s = readJSON(join(area, 'state.json'), {});
  console.log(JSON.stringify({ recording: true, started_at: cfg.started_at, bytes: s.bytes || 0, truncated: s.truncated === true,
    segments: closedSegments(area) }));
}

// recordingAck removes segments vmmd has stored.
export function recordingAck(argv, area = recordingArea()) {
  for (const raw of argv) {
    const n = Number(raw);
    if (!Number.isInteger(n) || n < 1 || n > 999_999) {
      throw new Error('gregale-browser recording-ack: segment numbers are integers 1-999999');
    }
    rmSync(join(area, 'segments', segmentName(n)), { recursive: true, force: true });
  }
}

const RECORDING_SCREENCAST = { format: 'jpeg', quality: 50, maxWidth: 1280, maxHeight: 800, everyNthFrame: 1 };

// recordLoop runs in the browser's own process: once record-on wrote
// config.json it keeps a screencast on the active tab, writes frames,
// records navigations and tab changes, and closes segments.
export function recordLoop(area = recordingArea(), port = CDP_PORT) {
  let rec = null;
  let cast = null;
  let tabsSeen = '';
  const stopCast = () => {
    if (cast) {
      cast.ws.close();
      cast = null;
    }
  };
  const step = async () => {
    if (!rec) {
      if (!recordingConfig(area)) {
        return;
      }
      rec = new Recorder(area);
      recordEvent('started', {}, area);
    }
    let synced;
    try {
      synced = await syncTabs(port);
    } catch {
      return;
    }
    const tabs = tabsView(synced.state, synced.pages);
    const key = JSON.stringify(tabs.map((t) => [t.tab, t.active]));
    if (key !== tabsSeen) {
      tabsSeen = key;
      recordEvent('tabs', { tabs: tabs.map((t) => ({ tab: t.tab, url: t.url, active: t.active })) }, area);
    }
    const active = synced.pages.find((p) => p.id === synced.state.active);
    if (!active) {
      return;
    }
    if (cast && cast.target === active.id) {
      await guard(cast);
      return;
    }
    stopCast();
    const ws = await connect(active).catch(() => null);
    if (!ws) {
      return;
    }
    const cdp = cdpSession(ws);
    const mine = { target: active.id, ws, cdp, mask: cardMask(cdp, frameIndex(cdp), 'record'), epoch: 0, fresh: false, missed: false, shown: false,
      waiting: null, late: null, work: Promise.resolve() };
    cast = mine;
    cdp.on('Page.screencastFrame', (p) => {
      // Acknowledging after a frame interval is how Chromium is kept from
      // encoding frames the recorder would drop.
      setTimeout(() => cdp.send('Page.screencastFrameAck', { sessionId: p.sessionId }).catch(() => {}), 1000 / rec.cfg.fps);
      if (cast === mine) {
        const queued = mine.waiting !== null;
        mine.waiting = { data: p.data, epoch: mine.epoch, at: (p.metadata?.timestamp || 0) * 1000 };
        if (!queued) {
          mine.work = mine.work.then(() => keep(mine)).catch(() => {});
        }
      }
    });
    cdp.on('Page.frameNavigated', (p) => {
      if (cast === mine && p.frame && !p.frame.parentId) {
        recordEvent('navigate', { url: String(p.frame.url || '').slice(0, 2048) }, area);
      }
    });
    ws.addEventListener('close', () => {
      if (cast === mine) {
        cast = null;
      }
    });
    await cdp.send('Page.enable').catch(() => {});
    await cdp.send('Page.startScreencast', RECORDING_SCREENCAST).catch(() => {});
    await guard(mine);
  };
  // keep records the latest frame. Card details a person typed stay out of
  // it (ADR-20261128180713 §4): a frame is kept only when the page's are
  // covered after it, and were drawn so before it.
  const keep = async (c) => {
    const { data, epoch, at } = c.waiting;
    c.waiting = null;
    c.late = null;
    if (heldControl()) {
      // Nothing checked this frame, so it is not kept even if the person is
      // done by now: cover asks for a new one.
      c.missed = true;
      try {
        rec.pause();
      } catch {
        // A full area loses events, never the browser.
      }
      return;
    }
    if ((await c.mask.check(at, 2_500, { settle: CARD_RECORD_SETTLE_MS })) !== true) {
      c.missed = true; // the next step covers, and asks for a new frame
      return;
    }
    if (cast !== c || epoch !== c.epoch) {
      return;
    }
    try {
      if (rec.frame(data, { fresh: c.fresh })) {
        c.fresh = false;
      } else if (rec.wait() > 0) {
        later(c, { data, epoch });
      }
    } catch {
      // A full area loses frames, never the browser.
    }
  };
  // later keeps a frame that came too soon once fps allows, unless a newer
  // one comes: it may be the page's last change, which Chromium does not
  // send again. Its card details were checked when it came. One from before
  // a person took control or the screencast started again is dropped.
  const later = (c, late) => {
    c.late = late;
    setTimeout(() => {
      c.work = c.work.then(() => {
        if (c.late === late) {
          settle(c);
        }
      }).catch(() => {});
    }, Math.ceil(rec.wait()) + 5).unref();
  };
  // settle keeps the held frame, if it is still one to keep.
  const settle = (c, fresh = false) => {
    const late = c.late;
    c.late = null;
    if (late && cast === c && late.epoch === c.epoch && !heldControl()) {
      rec.frame(late.data, { fresh });
    }
  };
  // flush closes the last segment, for recording-take --final, with the
  // frames that already came: the one being checked, for up to a second,
  // and the one held for fps.
  const flush = async () => {
    const c = cast;
    if (c) {
      await Promise.race([c.work, new Promise((r) => setTimeout(r, 1000).unref())]);
      try {
        settle(c, true);
      } catch {
        // A full area loses frames, never the browser.
      }
    }
    rec.tick();
  };
  // cover keeps the dots on whenever no person holds control, so the one
  // typing sees their input. When they covered something, or frames were
  // lost, the screencast starts again for a frame drawn after them; the
  // epoch tells the earlier ones, which all come before stop's answer.
  const cover = async (c) => {
    if (heldControl()) {
      c.late = null;
      c.shown = c.shown || (await c.mask.uncoverAll());
      return;
    }
    c.shown = false;
    if ((await c.mask.cover()) !== true) {
      // What it did cover may have been drawn uncovered until now.
      c.missed = true;
      return;
    }
    if ((c.mask.changed || c.missed) && !heldControl()) {
      c.missed = false;
      await c.cdp.send('Page.stopScreencast').catch(() => {});
      c.epoch++;
      c.fresh = true;
      await c.cdp.send('Page.startScreencast', RECORDING_SCREENCAST).catch(() => {});
    }
  };
  const guard = (c) => {
    c.work = c.work.then(() => cover(c)).catch(() => {});
    return c.work;
  };
  let busy = false;
  let flushing = false;
  const timer = setInterval(() => {
    // Segments close on time however long the page takes to answer.
    try {
      if (rec && !flushing && existsSync(join(area, 'flush'))) {
        flushing = true;
        flush().catch(() => {}).finally(() => {
          flushing = false;
        });
      } else if (!flushing) {
        rec?.tick();
      }
    } catch {
      // A full area loses frames, never the browser.
    }
    if (busy) {
      return;
    }
    busy = true;
    step().catch(() => {}).finally(() => {
      busy = false;
    });
  }, 1000);
  timer.unref();
}

// PROFILE_SKIP are what a saved profile leaves out (ADR-20261128180713 §2):
// caches anywhere in it, Chromium's locks, and its session files and form
// history, which hold what was typed into a page's fields.
export const PROFILE_SKIP = new Set(['Cache', 'Code Cache', 'GPUCache', 'ShaderCache', 'GrShaderCache', 'GraphiteDawnCache', 'DawnCache',
  'DawnGraphiteCache', 'DawnWebGPUCache', 'Crashpad', 'component_crx_cache', 'SingletonLock', 'SingletonSocket', 'SingletonCookie',
  'BrowserMetrics', 'Crash Reports', 'Sessions', 'Web Data', 'Web Data-journal']);
export const PROFILE_COOKIES = 'gregale-cookies.json';

// profileArea is the staging area vmmd archives a profile from and unpacks
// one into (sandboxproto.AreaBrowserProfile).
function profileArea() {
  return process.env.GREGALE_BROWSER_PROFILE_AREA || '/run/faas/browser-profile';
}

// copyProfile copies a profile directory without PROFILE_SKIP and without
// anything but files and directories. It counts the copy's file bytes, its
// files, and its entries (files and directories under to), which the load
// bounds.
export function copyProfile(from, to) {
  mkdirSync(to, { recursive: true, mode: 0o700 });
  let bytes = 0;
  let files = 0;
  let entries = 0;
  for (const entry of gone(() => readdirSync(from, { withFileTypes: true })) || []) {
    if (PROFILE_SKIP.has(entry.name)) {
      continue;
    }
    const src = join(from, entry.name);
    const dst = join(to, entry.name);
    if (entry.isDirectory()) {
      const sub = copyProfile(src, dst);
      bytes += sub.bytes;
      files += sub.files;
      entries += sub.entries + 1;
    } else if (entry.isFile()) {
      const size = gone(() => {
        cpSync(src, dst);
        return statSync(dst).size;
      });
      if (size === undefined) {
        continue;
      }
      bytes += size;
      files++;
      entries++;
    }
  }
  return { bytes, files, entries };
}

// gone runs fn, answering undefined when what it reads vanished: Chromium
// keeps writing a running profile (journals, leveldb logs, temp files), and
// a file it removed mid-copy is simply not in the copy.
function gone(fn) {
  try {
    return fn();
  } catch (err) {
    if (err && err.code === 'ENOENT') {
      return undefined;
    }
    throw err;
  }
}

// browserCDP runs fn on a CDP session with the browser target.
async function browserCDP(fn) {
  const version = await cdpJSON(CDP_PORT, 'GET', '/json/version');
  const ws = await connect(version);
  try {
    return await fn(cdpSession(ws));
  } finally {
    ws.close();
  }
}

// profileSave writes the profile to the area's save/: its files, which
// Chromium keeps writing, and its cookies as CDP reads them, session
// cookies too, so a login is in the copy whatever Chromium flushed.
async function profileSave() {
  const out = join(profileArea(), 'save');
  rmSync(out, { recursive: true, force: true });
  const cookies = await browserCDP(async (cdp) => (await cdp.send('Storage.getCookies', {})).cookies || []);
  const copied = copyProfile(profileDir(), out);
  const cookieJSON = JSON.stringify(cookies);
  writeFileSync(join(out, PROFILE_COOKIES), cookieJSON, { mode: 0o600 });
  process.stdout.write(JSON.stringify({ bytes: copied.bytes + Buffer.byteLength(cookieJSON), files: copied.files + 1,
    entries: copied.entries + 1, cookies: cookies.length }) + '\n');
}

// reloadProfile stops Chromium, replaces its profile with the area's load/,
// starts it again and sets the saved cookies. It answers the status
// profile-load prints.
async function reloadProfile(chromium, run) {
  const load = join(profileArea(), 'load');
  const exited = new Promise((r) => chromium.on('exit', r));
  chromium.kill('SIGTERM');
  const killer = setTimeout(() => chromium.kill('SIGKILL'), 10_000);
  await exited;
  clearTimeout(killer);
  rmSync(profileDir(), { recursive: true, force: true });
  rmSync(join(stateDir(), 'tabs.json'), { force: true });
  let cookies = [];
  if (existsSync(load)) {
    copyProfile(load, profileDir());
    try {
      cookies = JSON.parse(readFileSync(join(load, PROFILE_COOKIES), 'utf8'));
    } catch {
      cookies = [];
    }
    rmSync(join(profileDir(), PROFILE_COOKIES), { force: true });
    rmSync(load, { recursive: true, force: true });
  }
  run();
  if (!(await waitFor(CDP_PORT, 30))) {
    return { ok: false, error: 'Chromium did not answer on its DevTools port within 30 s of the profile load' };
  }
  if (Array.isArray(cookies) && cookies.length > 0) {
    try {
      await browserCDP((cdp) => cdp.send('Storage.setCookies', { cookies }));
    } catch (err) {
      return { ok: false, error: `the saved cookies were not set: ${err.message}` };
    }
  }
  return { ok: true, cookies: Array.isArray(cookies) ? cookies.length : 0 };
}

// profileLoad asks the running browser to restart on the area's load/ and
// waits for it.
async function profileLoad() {
  const dir = stateDir();
  const done = join(dir, 'reloaded');
  rmSync(done, { force: true });
  const pid = Number(readFileSync(join(dir, 'browser.pid'), 'utf8'));
  process.kill(pid, 'SIGUSR2');
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    if (existsSync(done)) {
      const status = JSON.parse(readFileSync(done, 'utf8'));
      rmSync(done, { force: true });
      process.stdout.write(JSON.stringify(status) + '\n');
      exitAfterFlush(status.ok ? 0 : 1);
      return;
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  console.log('gregale-browser: the profile load did not finish within 60 s');
  process.exit(1);
}

// profileHandback prints whether a person handed back control in the live
// view since the last call, and clears it: vmmd then saves the profile (a
// login likely just happened).
function profileHandback() {
  const marker = join(stateDir(), 'handback');
  const handed = existsSync(marker);
  rmSync(marker, { force: true });
  process.stdout.write(JSON.stringify({ handback: handed }) + '\n');
}

// ---- Downloads (ADR-20261201180101 §2) -------------------------------------
//
// start saves the browser's downloads into the workspace's downloads/ (a
// CDP client that sets its own download behavior for its context keeps
// it). Chromium writes each download under downloads/.incoming/<guid>; the
// watcher renames a finished one to the name the site suggested, and
// cancels and deletes one past the plan's cap or the workspace's free
// space. downloads.json in the state dir logs them; act reports the ones
// it has not reported yet in its snapshot's downloads.

const MB = 1 << 20;
export const DOWNLOAD_DEFAULT_MB = 100;
const DOWNLOAD_MAX_MB = 4096;
// DOWNLOADS_KEPT bounds downloads.json; DOWNLOAD_FREE_RESERVE is the space
// a download leaves free in the workspace.
const DOWNLOADS_KEPT = 100;
const DOWNLOAD_FREE_RESERVE = 16 * MB;
const DOWNLOAD_NAME_MAX = 200;

export function downloadsDir() {
  return process.env.GREGALE_BROWSER_DOWNLOADS || '/workspace/downloads';
}

// downloadMaxBytes is the plan's cap vmmd puts in the start command's
// environment; a browser started without it (from an SDK) uses the default.
export function downloadMaxBytes(env = process.env) {
  const raw = env.GREGALE_BROWSER_DOWNLOAD_MAX_MB;
  const n = raw === undefined || raw === '' ? DOWNLOAD_DEFAULT_MB : Number(raw);
  if (!Number.isInteger(n) || n < 0 || n > DOWNLOAD_MAX_MB) {
    return DOWNLOAD_DEFAULT_MB * MB;
  }
  return n * MB;
}

// downloadName makes a site's suggested name a plain file name: no
// directories, control characters or leading dots, at most
// DOWNLOAD_NAME_MAX bytes, keeping its extension.
export function downloadName(suggested) {
  let name = String(suggested || '')
    .split(/[\\/]/)
    .pop()
    .replace(/[\u0000-\u001f\u007f]/g, '')
    .replace(/^[.\s]+/, '')
    .trim();
  if (!name) {
    return 'download';
  }
  if (Buffer.byteLength(name) > DOWNLOAD_NAME_MAX) {
    const dot = name.lastIndexOf('.');
    const ext = dot > 0 && name.length - dot <= 16 ? name.slice(dot) : '';
    let stem = ext ? name.slice(0, dot) : name;
    while (Buffer.byteLength(stem + ext) > DOWNLOAD_NAME_MAX) {
      stem = stem.slice(0, -1);
    }
    name = stem + ext;
  }
  return name;
}

// uniqueName is name, or name (1), (2)... when dir already has it.
export function uniqueName(dir, name, exists = existsSync) {
  if (!exists(join(dir, name))) {
    return name;
  }
  const dot = name.lastIndexOf('.');
  const stem = dot > 0 ? name.slice(0, dot) : name;
  const ext = dot > 0 ? name.slice(dot) : '';
  for (let i = 1; ; i++) {
    const candidate = `${stem} (${i})${ext}`;
    if (!exists(join(dir, candidate))) {
      return candidate;
    }
  }
}

// workspacePath is a download's path as the files API names it: relative
// to /workspace when it is inside it.
export function workspacePath(path) {
  return path.startsWith('/workspace/') ? path.slice('/workspace/'.length) : path;
}

function downloadLogPath(dir = stateDir()) {
  return join(dir, 'downloads.json');
}

export function readDownloads(dir = stateDir()) {
  const v = readJSON(downloadLogPath(dir), []);
  return Array.isArray(v) ? v : [];
}

function writeDownloads(list, dir = stateDir()) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  writeJSONAtomic(downloadLogPath(dir), list.slice(-DOWNLOADS_KEPT));
}

// downloadTracker decides what each CDP download event does; the watcher
// carries it out. free() is the workspace's free bytes.
export function downloadTracker({ dir, maxBytes, free, now = Date.now, log = { read: readDownloads, write: writeDownloads } }) {
  const update = (guid, fields) => {
    const list = log.read();
    const i = list.findIndex((d) => d.guid === guid);
    if (i < 0) {
      return undefined;
    }
    list[i] = { ...list[i], ...fields };
    log.write(list);
    return list[i];
  };
  return {
    begin({ guid, suggestedFilename }) {
      const list = log.read();
      list.push({ guid, name: downloadName(suggestedFilename), state: 'in_progress', bytes: 0, started_at: now() });
      log.write(list);
    },
    // progress answers {cancel: reason}, {done: {name}} or nothing.
    progress({ guid, receivedBytes = 0, totalBytes = 0, state }) {
      const entry = log.read().find((d) => d.guid === guid);
      if (!entry || entry.state !== 'in_progress') {
        return {};
      }
      if (state === 'canceled') {
        update(guid, { state: 'canceled', reason: 'canceled', bytes: receivedBytes });
        return {};
      }
      if (receivedBytes > maxBytes || totalBytes > maxBytes) {
        update(guid, { state: 'canceled', reason: 'too_large', bytes: receivedBytes });
        return { cancel: 'too_large' };
      }
      if (state !== 'completed' && free() - Math.max(0, totalBytes - receivedBytes) < DOWNLOAD_FREE_RESERVE) {
        update(guid, { state: 'canceled', reason: 'workspace_full', bytes: receivedBytes });
        return { cancel: 'workspace_full' };
      }
      if (state === 'completed') {
        const name = uniqueName(dir, entry.name);
        update(guid, { state: 'completed', name, path: workspacePath(join(dir, name)), bytes: receivedBytes });
        return { done: { name } };
      }
      update(guid, { bytes: receivedBytes });
      return {};
    },
  };
}

function freeBytes(dir) {
  try {
    const s = statfsSync(dir);
    return Number(s.bavail) * Number(s.bsize);
  } catch {
    return Number.MAX_SAFE_INTEGER;
  }
}

// watchDownloads keeps the browser saving downloads into the workspace,
// reconnecting after Chromium restarts (a profile load). A cap of 0 denies
// downloads.
async function watchDownloads(port = CDP_PORT, dir = downloadsDir(), maxBytes = downloadMaxBytes()) {
  const incoming = join(dir, '.incoming');
  for (;;) {
    try {
      const version = await cdpJSON(port, 'GET', '/json/version');
      const ws = await connect(version);
      const closed = new Promise((r) => ws.addEventListener('close', r, { once: true }));
      const cdp = cdpSession(ws);
      if (maxBytes === 0) {
        await cdp.send('Browser.setDownloadBehavior', { behavior: 'deny' });
      } else {
        mkdirSync(incoming, { recursive: true });
        const tracker = downloadTracker({ dir, maxBytes, free: () => freeBytes(dir) });
        cdp.on('Browser.downloadWillBegin', (p) => tracker.begin(p));
        cdp.on('Browser.downloadProgress', (p) => {
          const r = tracker.progress(p);
          const partial = join(incoming, p.guid);
          if (r.cancel) {
            cdp.send('Browser.cancelDownload', { guid: p.guid }).catch(() => {});
            rmSync(partial, { force: true });
            recordEvent('download', { name: readDownloads().find((d) => d.guid === p.guid)?.name, state: 'canceled', reason: r.cancel });
          } else if (r.done) {
            try {
              renameSync(partial, join(dir, r.done.name));
            } catch (err) {
              console.error(`gregale-browser: keep download: ${err.message}`);
            }
            const d = readDownloads().find((x) => x.guid === p.guid);
            recordEvent('download', { path: d?.path, bytes: d?.bytes, state: 'completed' });
          }
        });
        await cdp.send('Browser.setDownloadBehavior', { behavior: 'allowAndName', downloadPath: incoming, eventsEnabled: true });
      }
      await closed;
    } catch {
      // Chromium is starting or restarting.
    }
    await new Promise((r) => setTimeout(r, 1000));
  }
}

// actionDownloads is what act reports: downloads it has not reported in a
// final state. It waits, until deadline, for ones still in progress.
export async function actionDownloads(deadline, dir = stateDir(), now = Date.now, sleep = (ms) => new Promise((r) => setTimeout(r, ms))) {
  const reportedPath = join(dir, 'downloads-reported.json');
  const reported = new Set(readJSON(reportedPath, []));
  let pending = readDownloads(dir).filter((d) => !reported.has(d.guid));
  while (pending.some((d) => d.state === 'in_progress') && now() < deadline) {
    await sleep(200);
    pending = readDownloads(dir).filter((d) => !reported.has(d.guid));
  }
  const out = pending.map((d) => {
    const v = { state: d.state, bytes: d.bytes };
    if (d.path) {
      v.path = d.path;
    } else {
      v.name = d.name;
    }
    if (d.reason) {
      v.reason = d.reason;
    }
    return v;
  });
  const final = pending.filter((d) => d.state !== 'in_progress').map((d) => d.guid);
  if (final.length > 0) {
    const kept = new Set(readDownloads(dir).map((d) => d.guid));
    writeJSONAtomic(reportedPath, [...reported, ...final].filter((g) => kept.has(g)));
  }
  return out;
}

// --- Network and console capture (ADR-20261206083500) -----------------------
//
// start keeps the last CAPTURE_REQUESTS_MAX requests and CAPTURE_CONSOLE_MAX
// console entries of every page in memory (§1) and serves them on a unix
// socket in the private state directory; act's network, console,
// network_body and har read it there. Secret header values are redacted
// before they are kept (§2); bodies are kept only with
// GREGALE_BROWSER_CAPTURE_BODIES=1 (§3).

// CAPTURE_KINDS are act's capture reads, as api.SandboxBrowserCaptureKinds.
export const CAPTURE_KINDS = ['network', 'console', 'network_body', 'har'];
// CAPTURE_EARLY_HANDLED_MAX bounds request rule marks waiting for their
// request to be logged (ADR-20261214102716 §5).
export const CAPTURE_EARLY_HANDLED_MAX = 256;
// The bounds as pkg/api/limits.go has them.
export const CAPTURE_REQUESTS_MAX = 1000;
export const CAPTURE_CONSOLE_MAX = 1000;
const CAPTURE_READ_MAX = 500;
const CAPTURE_READ_DEFAULT = 100;
export const CAPTURE_BODY_MAX = 1 << 20;
const CAPTURE_REQUEST_BODY_MAX = 64 << 10;
export const CAPTURE_BODY_READ_MAX = 128 << 10;
// A read's answer stays under vmmd's output cap (SandboxTaskOutputMaxBytes)
// with room for act's own fields.
export const CAPTURE_OUTPUT_MAX = (256 << 10) - (8 << 10);
const CAPTURE_HEADER_MAX = 1024;
const CAPTURE_URL_MAX = 4096;
const CAPTURE_TEXT_MAX = 4096;
// An iframe's or worker's Chromium body buffer is this fraction of the
// session's budget; a page's is all of it.
const CAPTURE_CHILD_BUFFER_DIVISOR = 4;
// The smallest plan budget, for a start that was given none.
const CAPTURE_BODIES_DEFAULT_MB = 16;
const CAPTURE_BODIES_MAX_MB = 64;
const CAPTURE_LEVELS = ['all', 'warning', 'error'];
const HAR_FREE_RESERVE = 16 << 20;

// captureSettings reads whether the session keeps bodies and how many bytes
// of them (vmmd sets the plan's GREGALE_BROWSER_CAPTURE_BODIES_MB).
export function captureSettings(env = process.env) {
  const mb = Number(env.GREGALE_BROWSER_CAPTURE_BODIES_MB);
  const budget = Number.isInteger(mb) && mb > 0 ? Math.min(mb, CAPTURE_BODIES_MAX_MB) : CAPTURE_BODIES_DEFAULT_MB;
  return { bodies: env.GREGALE_BROWSER_CAPTURE_BODIES === '1', bodiesMax: budget << 20 };
}

const SECRET_HEADERS = new Set(['cookie', 'set-cookie', 'authorization', 'proxy-authorization', 'x-api-key', 'x-auth-token', 'x-csrf-token']);
// A header or URL parameter whose name contains one of these is secret.
// Some ordinary names match too (author, keyword); their values are lost,
// never a secret kept.
const SECRET_WORDS = ['token', 'secret', 'password', 'passwd', 'session', 'auth', 'key', 'signature', 'credential', 'csrf', 'xsrf'];
// URL parameters named exactly these are secret too: OAuth codes and
// signed URLs' signatures.
const SECRET_PARAMS = new Set(['code', 'sig', 'jwt', 'otp']);
// Headers that carry a URL, whose secret parameters are redacted.
const URL_HEADERS = new Set(['location', 'content-location', 'referer', 'refresh']);

// secretHeader reports whether a header's value is never kept (§2).
export function secretHeader(name) {
  const n = String(name).toLowerCase();
  return SECRET_HEADERS.has(n) || SECRET_WORDS.some((w) => n.includes(w));
}

// secretParam reports whether a query or fragment parameter's value is
// never kept (§2).
export function secretParam(name) {
  const n = String(name).toLowerCase();
  return SECRET_PARAMS.has(n) || SECRET_WORDS.some((w) => n.includes(w));
}

function redactPairs(part) {
  return part.split('&').map((pair) => {
    const eq = pair.indexOf('=');
    if (eq < 0) {
      return pair;
    }
    let name = pair.slice(0, eq);
    try {
      name = decodeURIComponent(name.replace(/\+/g, ' '));
    } catch {
      // A malformed escape: match the name as written.
    }
    return secretParam(name) ? `${pair.slice(0, eq)}=[redacted]` : pair;
  }).join('&');
}

// redactURL is url with its secret query and fragment parameters'
// values [redacted]; the rest of it is kept as written.
export function redactURL(url) {
  const s = String(url ?? '');
  if (s.startsWith('data:')) {
    return s;
  }
  const hash = s.indexOf('#');
  let base = hash >= 0 ? s.slice(0, hash) : s;
  const fragment = hash >= 0 ? `#${redactPairs(s.slice(hash + 1))}` : '';
  const q = base.indexOf('?');
  if (q >= 0) {
    base = `${base.slice(0, q)}?${redactPairs(base.slice(q + 1))}`;
  }
  return base + fragment;
}

// cut is s within max characters and whether it was cut.
export function cut(s, max) {
  const text = String(s ?? '');
  if (text.length <= max) {
    return { text, truncated: false };
  }
  return { text: Array.from(text).slice(0, max).join(''), truncated: true };
}

// redactHeaders is headers as kept: a secret header's value is [redacted],
// any other value is cut at CAPTURE_HEADER_MAX characters.
export function redactHeaders(headers) {
  const out = {};
  for (const [name, value] of Object.entries(headers || {})) {
    if (secretHeader(name)) {
      out[name] = '[redacted]';
      continue;
    }
    const c = cut(URL_HEADERS.has(name.toLowerCase()) ? redactURL(value) : value, CAPTURE_HEADER_MAX);
    out[name] = c.truncated ? `${c.text} [truncated]` : c.text;
  }
  return out;
}

const CONSOLE_LEVELS = { error: 'error', assert: 'error', warning: 'warning', debug: 'debug', verbose: 'debug' };

function remoteText(o) {
  if (!o) {
    return '';
  }
  if (o.value !== undefined) {
    return typeof o.value === 'string' ? o.value : JSON.stringify(o.value);
  }
  return o.unserializableValue ?? o.description ?? o.type ?? '';
}

// consoleFromAPI is a Runtime.consoleAPICalled event as a console entry.
export function consoleFromAPI(p) {
  const frame = p.stackTrace?.callFrames?.[0];
  return { time: p.timestamp, level: CONSOLE_LEVELS[p.type] || 'info', source: 'console', text: (p.args || []).map(remoteText).join(' '),
    url: frame?.url || '', line: frame ? frame.lineNumber + 1 : 0 };
}

// consoleFromException is a Runtime.exceptionThrown event as one.
export function consoleFromException(p) {
  const d = p.exceptionDetails || {};
  return { time: p.timestamp, level: 'error', source: 'exception', text: d.exception?.description || d.text || 'Uncaught exception',
    url: d.url || '', line: d.lineNumber !== undefined ? d.lineNumber + 1 : 0 };
}

// consoleFromLog is a Log.entryAdded event (the browser's own) as one.
export function consoleFromLog(p) {
  const e = p.entry || {};
  return { time: e.timestamp, level: CONSOLE_LEVELS[e.level] || 'info', source: 'log', text: e.text || '', url: e.url || '',
    line: e.lineNumber !== undefined ? e.lineNumber + 1 : 0 };
}

function bodyBytes(data, base64) {
  return base64 ? Buffer.byteLength(data, 'base64') : Buffer.byteLength(data);
}

// captureStore is start's buffer: requests keyed by their CDP session and
// request ID while they run, kept in seq order, oldest dropped first. Each
// request also has a version, bumped whenever it changes (it starts, ends
// or gets its body); network reads page by version, so a request read while
// pending is read again once it ends.
export function captureStore({ requestsMax = CAPTURE_REQUESTS_MAX, consoleMax = CAPTURE_CONSOLE_MAX, bodies = false,
  bodiesMax = CAPTURE_BODIES_DEFAULT_MB << 20, scrub = (v) => v,
  scrubBase64 = (v) => v } = {}) {
  const requests = [];
  const live = new Map();
  const logs = [];
  let requestSeq = 0;
  let consoleSeq = 0;
  let version = 0;
  let requestsDropped = 0;
  let consoleDropped = 0;
  // The requests holding a body, oldest kept first.
  const withBody = new Set();
  // visited: the http(s) origins the default context's pages and frames
  // opened, least recent first, for a storage state export
  // (ADR-20261206194509 §4).
  const visited = new Set();
  // early: request rules' marks for requests not logged yet.
  const early = new Map();
  let heldBytes = 0;

  const dropBody = (e) => {
    if (e.body) {
      heldBytes -= e.body.held;
      e.body = undefined;
    }
    withBody.delete(e);
  };
  const close = (e, timestamp) => {
    e.version = ++version;
    live.delete(e.key);
    if (Number.isFinite(timestamp) && Number.isFinite(e.t0)) {
      e.durationMS = Math.max(0, Math.round((timestamp - e.t0) * 10_000) / 10);
    }
  };
  const respond = (e, r, type) => {
    e.status = r.status;
    e.statusText = r.statusText || '';
    e.mimeType = r.mimeType || '';
    e.responseHeaders = redactHeaders(r.headers);
    e.fromCache = e.fromCache || Boolean(r.fromDiskCache || r.fromPrefetchCache || r.fromServiceWorker);
    if (type) {
      e.type = type;
    }
  };
  return {
    bodies,
    bodiesMax,
    request(key, tab, p) {
      if (storageStatePageURL(p.request?.url)) {
        return; // the storage state tab's own page (ADR-20261206194509 §3)
      }
      const prior = live.get(key);
      if (prior && p.redirectResponse) {
        respond(prior, p.redirectResponse);
        prior.state = 'done';
        close(prior, p.timestamp);
      }
      const req = p.request || {};
      // Typed secrets go here, so neither a cut nor the reads' URL filter
      // tells part of one.
      const url = cut(scrub(redactURL(`${req.url || ''}${req.urlFragment || ''}`)), CAPTURE_URL_MAX);
      const e = { key, seq: ++requestSeq, version: ++version, tab, state: 'pending', method: req.method || 'GET', url: url.text, urlTruncated: url.truncated,
        type: p.type || '', initiator: p.initiator?.type || '', startedAt: new Date((p.wallTime || Date.now() / 1000) * 1000).toISOString(),
        t0: p.timestamp, requestHeaders: redactHeaders(req.headers), fromCache: false };
      if (typeof req.postData === 'string') {
        e.requestBodyBytes = Buffer.byteLength(req.postData);
        if (bodies) {
          // Before the cut, which could leave part of a typed secret.
          e.requestBody = Buffer.from(scrub(req.postData)).subarray(0, CAPTURE_REQUEST_BODY_MAX).toString('utf8');
        }
      } else if (req.hasPostData) {
        e.requestBodyBytes = -1;
      }
      const mark = early.get(key);
      if (mark) {
        early.delete(key);
        e.rule = mark.rule;
        e.handled = mark.how;
      }
      requests.push(e);
      live.set(key, e);
      while (requests.length > requestsMax) {
        const old = requests.shift();
        requestsDropped++;
        dropBody(old);
        if (live.get(old.key) === old) {
          live.delete(old.key);
        }
      }
      return e;
    },
    response(key, p) {
      const e = live.get(key);
      if (e && p.response) {
        respond(e, p.response, p.type);
      }
    },
    // handled marks the request a request rule handled
    // (ADR-20261214102716 §5).
    handled(key, rule, how) {
      const e = live.get(key);
      if (e) {
        e.rule = rule;
        e.handled = how;
        e.version = ++version;
        return;
      }
      // Paused before its request was logged: marked when it is.
      early.set(key, { rule, how });
      if (early.size > CAPTURE_EARLY_HANDLED_MAX) {
        early.delete(early.keys().next().value);
      }
    },
    servedFromCache(key) {
      const e = live.get(key);
      if (e) {
        e.fromCache = true;
      }
    },
    finished(key, p) {
      const e = live.get(key);
      if (!e) {
        return undefined;
      }
      e.state = 'done';
      e.encodedBytes = p.encodedDataLength;
      close(e, p.timestamp);
      return e;
    },
    failed(key, p) {
      const e = live.get(key);
      if (!e) {
        return;
      }
      e.state = 'failed';
      e.error = p.blockedReason ? `blocked: ${p.blockedReason}` : p.canceled ? 'canceled' : p.errorText || 'failed';
      if (p.type) {
        e.type = p.type;
      }
      close(e, p.timestamp);
    },
    // setBody keeps a finished response's body, dropping the oldest bodies
    // past the session's budget.
    setBody(e, data, base64) {
      if (!bodies || typeof data !== 'string' || !requests.includes(e) || bodyBytes(data, base64) > CAPTURE_BODY_MAX) {
        return false;
      }
      dropBody(e);
      const held = Buffer.byteLength(data);
      e.body = { data, base64: Boolean(base64), held };
      heldBytes += held;
      withBody.add(e);
      while (heldBytes > bodiesMax && withBody.size > 0) {
        dropBody(withBody.values().next().value);
      }
      if (!e.body) {
        return false;
      }
      e.version = ++version;
      return true;
    },
    console(tab, entry) {
      const text = cut(scrub(String(entry.text ?? '')), CAPTURE_TEXT_MAX);
      const url = cut(scrub(redactURL(entry.url)), CAPTURE_URL_MAX);
      const at = Number.isFinite(entry.time) ? new Date(entry.time) : new Date();
      logs.push({ seq: ++consoleSeq, tab, time: at.toISOString(), level: entry.level, source: entry.source, text: text.text,
        textTruncated: text.truncated, url: url.text, line: entry.line || 0 });
      while (logs.length > consoleMax) {
        logs.shift();
        consoleDropped++;
      }
    },
    // networkPage lists requests in the order they last changed, after
    // the version a previous read's next_after named: a request read while
    // pending comes again once it ends, so a reader keeps an entry by seq.
    networkPage({ limit = CAPTURE_READ_DEFAULT, after = 0, urlContains = '', errorsOnly = false } = {}, maxBytes = CAPTURE_OUTPUT_MAX) {
      const match = (e) => (!urlContains || e.url.includes(urlContains)) && (!errorsOnly || e.state === 'failed' || e.status >= 400);
      const changed = requests.filter((e) => e.version > after).sort((a, b) => a.version - b.version);
      return page(changed, (e) => e.version, match, networkView, limit, after, maxBytes, { dropped: requestsDropped, pending: live.size });
    },
    consolePage({ limit = CAPTURE_READ_DEFAULT, after = 0, level = 'all' } = {}, maxBytes = CAPTURE_OUTPUT_MAX) {
      const match = (e) => level === 'all' || e.level === 'error' || (level === 'warning' && e.level === 'warning');
      return page(logs, (e) => e.seq, match, consoleView, limit, after, maxBytes, { dropped: consoleDropped });
    },
    body(seq) {
      if (!bodies) {
        throw new Error('this session does not keep bodies; create it with capture_bodies');
      }
      const e = requests.find((r) => r.seq === seq);
      if (!e) {
        throw new Error(`request ${seq} is not in the capture: it rolled off or never existed`);
      }
      if (!e.body) {
        throw new Error(`request ${seq} has no kept body: it is pending, had none, was over ${CAPTURE_BODY_MAX >> 20} MiB or was dropped for newer ones`);
      }
      // Before the cut, as a request's body is.
      const raw = e.body.base64 ? Buffer.from(scrubBase64(e.body.data), 'base64') : Buffer.from(scrub(e.body.data));
      // A text body JSON escapes heavily (control characters) is cut
      // further, so the answer always fits vmmd's output cap.
      for (let n = Math.min(raw.length, CAPTURE_BODY_READ_MAX); ; n = Math.floor(n * 3 / 4)) {
        const part = raw.subarray(0, n);
        const out = { entry: seq, mime_type: e.mimeType || '', encoding: e.body.base64 ? 'base64' : 'text',
          body: e.body.base64 ? part.toString('base64') : part.toString('utf8'), truncated: n < raw.length };
        if (n === 0 || Buffer.byteLength(JSON.stringify(out)) <= CAPTURE_OUTPUT_MAX) {
          return out;
        }
      }
    },
    har() {
      return harLog(requests.filter((e) => e.state !== 'pending'));
    },
    // visit remembers url's origin for an export.
    visit(url) {
      const origin = webOrigin(url);
      if (!origin || storageStatePageURL(url)) {
        return;
      }
      visited.delete(origin);
      visited.add(origin);
      if (visited.size > ORIGINS_SEEN_MAX) {
        visited.delete(visited.values().next().value);
      }
    },
    origins() {
      return [...visited].reverse();
    },
    // held is the bodies kept and their bytes.
    held() {
      return { bodies: withBody.size, bytes: heldBytes };
    },
  };
}

// page is up to limit entries of list (in cursor order) past after that
// match, within maxBytes of JSON. next_after is the cursor of the last
// entry it looked at: one returned, or one that did not match.
function page(list, cursor, match, view, limit, after, maxBytes, extra) {
  const want = Math.min(Math.max(limit || CAPTURE_READ_DEFAULT, 1), CAPTURE_READ_MAX);
  const entries = [];
  let bytes = 256;
  let nextAfter = after;
  for (const e of list) {
    const c = cursor(e);
    if (c <= after) {
      continue;
    }
    if (!match(e)) {
      nextAfter = c;
      continue;
    }
    const v = view(e);
    let size = Buffer.byteLength(JSON.stringify(v)) + 1;
    if (entries.length === 0 && bytes + size > maxBytes && v.request_headers) {
      // One request whose headers alone pass the answer's size still reads,
      // without them, so a reader paging with after never sticks on it.
      delete v.request_headers;
      delete v.response_headers;
      v.headers_omitted = true;
      size = Buffer.byteLength(JSON.stringify(v)) + 1;
    }
    if (entries.length >= want || bytes + size > maxBytes) {
      break;
    }
    entries.push(v);
    bytes += size;
    nextAfter = c;
  }
  return { entries, next_after: nextAfter, ...extra };
}

function networkView(e) {
  const v = { seq: e.seq, tab: e.tab, state: e.state, method: e.method, url: e.url, type: e.type, started_at: e.startedAt };
  if (e.urlTruncated) {
    v.url_truncated = true;
  }
  if (e.status) {
    v.status = e.status;
    v.status_text = e.statusText;
  }
  for (const [k, f] of [['mime_type', 'mimeType'], ['error', 'error'], ['initiator', 'initiator'], ['duration_ms', 'durationMS'],
    ['encoded_bytes', 'encodedBytes'], ['request_body_bytes', 'requestBodyBytes']]) {
    if (e[f] !== undefined && e[f] !== '') {
      v[k] = e[f];
    }
  }
  if (e.fromCache) {
    v.from_cache = true;
  }
  if (e.rule) {
    v.rule = e.rule;
    v.handled = e.handled;
  }
  v.request_headers = e.requestHeaders;
  if (e.responseHeaders) {
    v.response_headers = e.responseHeaders;
  }
  if (e.body) {
    v.has_body = true;
  }
  return v;
}

function consoleView(e) {
  const v = { seq: e.seq, tab: e.tab, time: e.time, level: e.level, source: e.source, text: e.text };
  if (e.textTruncated) {
    v.text_truncated = true;
  }
  if (e.url) {
    v.url = e.url;
    v.line = e.line;
  }
  return v;
}

function headerList(h) {
  return Object.entries(h || {}).map(([name, value]) => ({ name, value }));
}

function headerValue(h, name) {
  const k = Object.keys(h || {}).find((n) => n.toLowerCase() === name);
  return k ? h[k] : '';
}

// harLog is HAR 1.2 of the finished and failed requests, with their bodies
// when the session kept them.
export function harLog(entries) {
  return {
    log: {
      version: '1.2',
      creator: { name: 'gregale-browser', version: '1' },
      pages: [],
      entries: entries.map((e) => {
        let query = [];
        try {
          query = [...new URL(e.url).searchParams].map(([name, value]) => ({ name, value }));
        } catch {
          // Not a URL a parser takes (data:, blob:, a truncated one).
        }
        const request = { method: e.method, url: e.url, httpVersion: '', headers: headerList(e.requestHeaders), queryString: query, cookies: [],
          headersSize: -1, bodySize: e.requestBodyBytes ?? 0 };
        if (e.requestBody !== undefined) {
          request.postData = { mimeType: headerValue(e.requestHeaders, 'content-type'), text: e.requestBody };
        }
        const content = { size: e.body ? bodyBytes(e.body.data, e.body.base64) : e.encodedBytes ?? 0, mimeType: e.mimeType || '' };
        if (e.body) {
          content.text = e.body.data;
          if (e.body.base64) {
            content.encoding = 'base64';
          }
        }
        const out = {
          startedDateTime: e.startedAt,
          time: e.durationMS ?? 0,
          request,
          response: { status: e.status || 0, statusText: e.statusText || '', httpVersion: '', headers: headerList(e.responseHeaders), cookies: [],
            content, redirectURL: headerValue(e.responseHeaders, 'location'), headersSize: -1, bodySize: e.encodedBytes ?? -1 },
          cache: {},
          timings: { send: 0, wait: e.durationMS ?? 0, receive: 0 },
        };
        if (e.error) {
          out._error = e.error;
        }
        if (e.type) {
          out._resourceType = e.type.toLowerCase();
        }
        return out;
      }),
    },
  };
}

// capturePageCommands enable capture on an attached target: a page or an
// iframe also auto-attaches its own children (out-of-process iframes and
// dedicated workers), paused, so their first requests are seen too. With
// bodies, Chromium buffers at most the session's budget of them for a page
// and a fraction of it for an iframe or worker.
export function capturePageCommands(type, bodies, bodiesMax = CAPTURE_BODIES_DEFAULT_MB << 20) {
  const total = type === 'page' ? bodiesMax : Math.max(CAPTURE_BODY_MAX, Math.floor(bodiesMax / CAPTURE_CHILD_BUFFER_DIVISOR));
  const network = ['Network.enable', bodies ? { maxTotalBufferSize: total, maxResourceBufferSize: Math.min(CAPTURE_BODY_MAX, total) } : {}];
  if (type === 'worker') {
    return [network, ['Runtime.enable', {}]];
  }
  return [network, ['Runtime.enable', {}], ['Log.enable', {}],
    ['Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: true, flatten: true }]];
}

// watchCapture feeds a browser connection's page events into store. tabOf
// maps a CDP session to the page target it belongs to.
export function watchCapture(cdp, tabOf, store) {
  const key = (s, id) => `${s || ''}:${id}`;
  const tab = (s) => tabOf.get(s) || '';
  cdp.on('Network.requestWillBeSent', (p, s) => store.request(key(s, p.requestId), tab(s), p));
  cdp.on('Network.responseReceived', (p, s) => store.response(key(s, p.requestId), p));
  cdp.on('Network.requestServedFromCache', (p, s) => store.servedFromCache(key(s, p.requestId)));
  cdp.on('Network.loadingFinished', (p, s) => {
    const e = store.finished(key(s, p.requestId), p);
    if (e && store.bodies && e.method !== 'OPTIONS' && (p.encodedDataLength ?? 0) <= CAPTURE_BODY_MAX) {
      cdp.send('Network.getResponseBody', { requestId: p.requestId }, s).then((r) => store.setBody(e, r.body, r.base64Encoded), () => {});
    }
  });
  cdp.on('Network.loadingFailed', (p, s) => store.failed(key(s, p.requestId), p));
  cdp.on('Runtime.consoleAPICalled', (p, s) => store.console(tab(s), consoleFromAPI(p)));
  cdp.on('Runtime.exceptionThrown', (p, s) => store.console(tab(s), consoleFromException(p)));
  cdp.on('Log.entryAdded', (p, s) => store.console(tab(s), consoleFromLog(p)));
}

// ---- JavaScript dialogs (ADR-20261206152828) --------------------------------
//
// start answers every dialog a page opens (alert, confirm, prompt,
// beforeunload) by the session's policy, GREGALE_BROWSER_DIALOGS: auto
// (the default) accepts alerts and beforeunload and dismisses confirm and
// prompt; accept and dismiss answer everything one way; leave answers
// nothing. An action may arm one answer for its tab over the capture
// socket; a person holding control in the live view answers there instead.
// Every dialog is logged for act's report and the console capture.

export const DIALOG_POLICIES = ['auto', 'accept', 'dismiss', 'leave'];
export const DIALOG_LOG_MAX = 100;
export const DIALOG_TEXT_MAX = 1000;
export const DIALOG_CLIENT_GRACE_MS = 10_000;
// DIALOG_PAGE_COMMAND turns on a page's or iframe's dialog events.
export const DIALOG_PAGE_COMMAND = ['Page.enable', {}];

// dialogSettings reads the session's dialog policy.
export function dialogSettings(env = process.env) {
  const p = env.GREGALE_BROWSER_DIALOGS;
  return { policy: DIALOG_POLICIES.includes(p) ? p : 'auto' };
}

// dialogAnswer is how policy answers a dialog of type: {accept,
// promptText}, or null when the policy leaves it open.
export function dialogAnswer(policy, type, defaultPrompt = '') {
  switch (policy) {
    case 'leave':
      return null;
    case 'accept':
      return type === 'prompt' ? { accept: true, promptText: defaultPrompt } : { accept: true };
    case 'dismiss':
      return { accept: false };
    default:
      return { accept: type === 'alert' || type === 'beforeunload' };
  }
}

// dialogText is a dialog as one console line.
export function dialogText(e) {
  return `${e.type} ${JSON.stringify(e.message)} → ${e.answer}${e.by ? ` (${e.by})` : ''}`;
}

// dialogView is a logged dialog as act and the live view report it.
export function dialogView(e) {
  const v = { type: e.type, message: e.message, url: e.url, answer: e.answer, by: e.by, tab: e.tab };
  if (e.type === 'prompt') {
    v.default_prompt = e.default_prompt;
  }
  return v;
}

// dialogStore holds the dialogs a session's pages opened: the last max of
// them, those open on each tab (a page and its out-of-process iframes may
// each have one) with how to answer them, and the answers actions armed. humanControl, the clock and timers are injected so tests
// drive it; log hears each dialog as it opens and as it is answered.
export function dialogStore({ policy = 'auto', max = DIALOG_LOG_MAX, humanControl = () => false, grace = DIALOG_CLIENT_GRACE_MS,
  now = Date.now, log = () => {}, timers = { set: setTimeout, clear: clearTimeout } } = {}) {
  const entries = [];
  let seq = 0;
  const open = new Map(); // tab → [{ entry, send, timer, key }], oldest first
  const first = (tab) => (open.get(tab) || [])[0];
  const drop = (o) => {
    const list = (open.get(o.entry.tab) || []).filter((x) => x !== o);
    if (list.length) {
      open.set(o.entry.tab, list);
    } else {
      open.delete(o.entry.tab);
    }
    timers.clear(o.timer);
  };
  const armed = new Map(); // tab → { accept, text }
  const listeners = new Set();
  const changed = () => listeners.forEach((f) => f());
  const settle = (o, accept, text, by) => {
    drop(o);
    o.entry.answer = accept ? 'accepted' : 'dismissed';
    o.entry.by = by;
    o.entry.rev = ++seq;
    log(o.entry);
    Promise.resolve().then(() => o.send(accept, text)).catch(() => {});
    changed();
    return { ...o.entry };
  };
  const byPolicy = (o) => {
    const a = dialogAnswer(policy, o.entry.type, o.entry.default_prompt);
    return a ? settle(o, a.accept, a.promptText, 'policy') : null;
  };
  return {
    policy,
    // opened records a dialog on tab and answers it if it may; send(accept,
    // text) answers it in the browser. client: the page is in a context a
    // CDP client created, which may answer its own dialogs first. key names
    // the CDP session that showed it: a session has one dialog at a time.
    opened(tab, p, send, { client = false, key = '' } = {}) {
      const entry = { seq: ++seq, rev: seq, tab, type: p.type || 'alert', message: cut(p.message || '', CAPTURE_TEXT_MAX).text,
        url: cut(redactURL(p.url || ''), CAPTURE_URL_MAX).text, answer: 'open', by: '', time: now() };
      if (entry.type === 'prompt') {
        entry.default_prompt = cut(p.defaultPrompt || '', CAPTURE_TEXT_MAX).text;
      }
      entries.push(entry);
      if (entries.length > max) {
        entries.shift();
      }
      for (const prev of (open.get(tab) || []).filter((x) => x.key === key)) {
        drop(prev); // its close went unheard
      }
      const o = { entry, send, key };
      open.set(tab, [...(open.get(tab) || []), o]);
      const arm = armed.get(tab);
      if (arm) {
        armed.delete(tab);
        return settle(o, arm.accept, arm.text, 'action');
      }
      if (!humanControl()) {
        if (client) {
          o.timer = timers.set(() => {
            if ((open.get(tab) || []).includes(o) && !humanControl()) {
              byPolicy(o);
            }
          }, grace);
        } else {
          const answered = byPolicy(o);
          if (answered) {
            return answered;
          }
        }
      }
      log(entry);
      changed();
      return { ...entry };
    },
    // closed hears that tab's dialog closed: one start did not answer was
    // answered by a CDP client (or went with its page).
    closed(tab, p = {}, key = '') {
      const o = (open.get(tab) || []).find((x) => x.key === key);
      if (!o) {
        return;
      }
      drop(o);
      o.entry.answer = p.result ? 'accepted' : 'dismissed';
      o.entry.by = 'client';
      o.entry.rev = ++seq;
      log(o.entry);
      changed();
    },
    // gone forgets a tab that closed.
    gone(tab) {
      const list = open.get(tab) || [];
      list.forEach(drop);
      if (list.length) {
        changed();
      }
      armed.delete(tab);
    },
    // reset forgets every open dialog: the browser restarted.
    reset() {
      for (const list of open.values()) {
        list.forEach((o) => timers.clear(o.timer));
      }
      open.clear();
      armed.clear();
      changed();
    },
    // arm answers tab's open dialog now, or the next one it opens.
    arm(tab, accept, text) {
      const o = first(tab);
      if (o) {
        return { answered: dialogView(settle(o, accept, text, 'action')) };
      }
      armed.set(tab, { accept, text });
      return { answered: null };
    },
    disarm(tab) {
      return armed.delete(tab);
    },
    // answer answers tab's open dialog for by (a person in the live view).
    answer(tab, accept, text, by = 'person') {
      const o = first(tab);
      return o ? settle(o, accept, text, by) : null;
    },
    openOn(tab) {
      const o = first(tab);
      return o ? { ...o.entry } : null;
    },
    // released applies the policy to dialogs left open while a person held
    // control.
    released() {
      for (const o of [...open.values()].flat()) {
        byPolicy(o);
      }
    },
    // list lists the dialogs that opened or were answered after the
    // counter was at after: an action that answers a dialog opened before
    // it reports that dialog.
    list(after = 0) {
      return { entries: entries.filter((e) => e.rev > after).map(dialogView), last: seq };
    },
    subscribe(f) {
      listeners.add(f);
      return () => listeners.delete(f);
    },
  };
}

// watchDialogs feeds a browser connection's dialog events into dialogs.
// tabOf maps a CDP session to its page target; client(session) reports
// whether the page is in a context a CDP client created.
export function watchDialogs(cdp, tabOf, dialogs, client = () => false) {
  const tab = (s) => tabOf.get(s) || '';
  cdp.on('Page.javascriptDialogOpening', (p, s) => {
    const send = (accept, text) => cdp.send('Page.handleJavaScriptDialog',
      text === undefined ? { accept } : { accept, promptText: text }, s);
    dialogs.opened(tab(s), p, send, { client: client(s), key: s || '' });
  });
  cdp.on('Page.javascriptDialogClosed', (p, s) => dialogs.closed(tab(s), p, s || ''));
}

// dialogRoute answers the capture socket's dialog requests: dialogs
// (after), dialog/open, dialog/arm and dialog/disarm (tab, accept, text).
export function dialogRoute(dialogs, path, params) {
  const tab = params.get('tab') || '';
  switch (path) {
    case '/dialogs':
      return dialogs.list(Number(params.get('after')) || 0);
    case '/dialog/open': {
      const e = dialogs.openOn(tab);
      return { dialog: e ? dialogView(e) : null };
    }
    case '/dialog/arm': {
      const text = params.get('text');
      if (text !== null && [...text].length > DIALOG_TEXT_MAX) {
        throw new Error(`a dialog answer's text is at most ${DIALOG_TEXT_MAX} characters`);
      }
      return dialogs.arm(tab, params.get('accept') === '1', text === null ? undefined : text);
    }
    case '/dialog/disarm':
      return { armed: dialogs.disarm(tab) };
    default:
      return undefined;
  }
}

// dialogClient is act's side of the dialog routes.
export function dialogClient(socket = captureSocket()) {
  const q = (path, params = {}) => captureRead(`${path}?${new URLSearchParams(params)}`, socket);
  return {
    last: async () => (await q('/dialogs', { after: Number.MAX_SAFE_INTEGER })).last,
    since: async (after) => (await q('/dialogs', { after })).entries,
    open: async (tab) => (await q('/dialog/open', { tab })).dialog,
    arm: async (tab, accept, text) => (await q('/dialog/arm', { tab, accept: accept ? '1' : '0', ...(text === undefined ? {} : { text }) })).answered,
    // disarm says whether an answer was still armed for tab.
    disarm: async (tab) => (await q('/dialog/disarm', { tab }).catch(() => ({}))).armed === true,
  };
}

// captureSocket is where start serves the capture.
export function captureSocket(dir = stateDir()) {
  return join(dir, 'capture.sock');
}

// captureQuery reads a capture read's query string.
export function captureQuery(params) {
  const int = (name) => {
    const v = params.get(name);
    return v === null ? undefined : Number(v);
  };
  return { limit: int('limit'), after: int('after') ?? 0, urlContains: params.get('url_contains') || '', errorsOnly: params.get('errors_only') === '1',
    level: params.get('level') || 'all', entry: int('entry') };
}

// captureServer serves store, and dialogs' routes (ADR-20261206152828 §3),
// on a unix socket only start's user reaches. A socket it cannot serve
// leaves the browser running without capture reads.
export function captureServer(store, path = captureSocket(), log = (m) => process.stderr.write(m), dialogs = null, rules = null,
  settings = { paymentFrames: paymentFramesSetting() }, shots = null, secrets = null) {
  const server = http.createServer(async (req, res) => {
    const u = new URL(req.url, 'http://capture');
    const q = captureQuery(u.searchParams);
    let status = 200;
    let out;
    let picture = false;
    let captured = true;
    try {
      out = dialogs && u.pathname.startsWith('/dialog') ? dialogRoute(dialogs, u.pathname, u.searchParams) : undefined;
      if (out === undefined && rules && u.pathname === '/request-rules') {
        out = await requestRulesRoute(rules, req.method, u.pathname, req.method === 'POST' ? await readRequestBody(req) : '');
      }
      if (out === undefined && shots && req.method === 'POST' && u.pathname === '/device-screenshot') {
        const { tab, params } = JSON.parse(await readRequestBody(req));
        out = { data: await shots.capture(tab, params) };
        picture = true;
      }
      if (out === undefined && secrets && req.method === 'POST' && u.pathname === '/secret') {
        const { value, code } = JSON.parse(await readRequestBody(req));
        secrets.add(value, code);
        out = { kept: true };
      }
      if (out === undefined && secrets && req.method === 'POST' && u.pathname === '/scrub') {
        out = { value: JSON.parse(await readRequestBody(req, 32 << 20)).value };
        captured = false;
      }
      switch (out === undefined ? u.pathname : '') {
        case '':
          break;
        case '/network':
          out = store.networkPage(q);
          break;
        case '/console':
          out = store.consolePage(q);
          break;
        case '/body':
          out = store.body(q.entry);
          break;
        case '/har':
          out = store.har();
          break;
        case '/origins':
          out = { origins: store.origins() };
          break;
        case '/settings':
          // ADR-20261128180713 §4: what act asks start for.
          out = { payment_frames: settings.paymentFrames === true };
          break;
        default:
          status = 404;
          out = { error: 'no such capture read' };
      }
    } catch (err) {
      status = 409;
      out = { error: err.message };
    }
    // What act and the HAR file get, with what type_secret typed taken out.
    // A picture's base64 is no text: a short secret may be in it by chance.
    if (secrets && !picture) {
      out = captured ? secrets.scrubCapture(out) : secrets.scrub(out);
    }
    res.writeHead(status, { 'content-type': 'application/json' });
    res.end(JSON.stringify(out));
  });
  server.on('error', (err) => log(`gregale-browser: network capture reads are off: ${err.message}\n`));
  try {
    rmSync(path, { force: true });
  } catch (err) {
    server.emit('error', err);
    return server;
  }
  server.listen(path);
  return server;
}

// captureArgs reads a capture read's flags; network's URL filter comes
// after --, so it is never a flag.
export function captureArgs(argv) {
  const kind = argv[0];
  if (!CAPTURE_KINDS.includes(kind)) {
    throw new Error(`gregale-browser act: kind must be one of ${CAPTURE_KINDS.join(', ')}`);
  }
  const rest = argv.slice(1);
  const dash = rest.indexOf('--');
  const flags = dash >= 0 ? rest.slice(0, dash) : rest;
  const out = { kind, timeout: 30, after: 0, urlContains: dash >= 0 ? rest[dash + 1] || '' : '', errorsOnly: false, level: 'all' };
  for (let i = 0; i < flags.length; i++) {
    const flag = flags[i];
    if (flag === '--errors') {
      out.errorsOnly = true;
      continue;
    }
    const raw = flags[++i];
    switch (flag) {
      case '--level':
        if (!CAPTURE_LEVELS.includes(raw)) {
          throw new Error(`gregale-browser act: --level must be one of ${CAPTURE_LEVELS.join(', ')}`);
        }
        out.level = raw;
        continue;
      case '--path':
        if (!uploadPath(raw) || !raw.endsWith('.har')) {
          throw new Error('gregale-browser act: --path must be a clean path under /workspace ending .har');
        }
        out.path = raw;
        continue;
      case '--action-id':
        if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(raw)) {
          throw new Error('gregale-browser act: --action-id must be a UUID');
        }
        out.actionId = raw;
        continue;
      default:
    }
    const value = Number(raw);
    const zeroOK = flag === '--after';
    if (!Number.isInteger(value) || value < (zeroOK ? 0 : 1)) {
      throw new Error(`gregale-browser act: ${flag} needs a ${zeroOK ? 'non-negative' : 'positive'} integer`);
    }
    switch (flag) {
      case '--limit':
        out.limit = Math.min(value, CAPTURE_READ_MAX);
        break;
      case '--after':
        out.after = value;
        break;
      case '--entry':
        out.entry = value;
        break;
      case '--timeout':
        out.timeout = value;
        break;
      case '--max-chars':
        break;
      default:
        throw new Error(`gregale-browser act: unknown flag ${flag}`);
    }
  }
  if (kind === 'network_body' && !out.entry) {
    throw new Error('gregale-browser act network_body: missing --entry');
  }
  return out;
}

// captureRead asks start's capture for path.
export function captureRead(path, socket = captureSocket()) {
  return new Promise((resolve, reject) => {
    const req = http.get({ socketPath: socket, path }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        let body;
        try {
          body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        } catch {
          reject(new Error('the capture answered with something that is not JSON'));
          return;
        }
        if (res.statusCode !== 200) {
          reject(new Error(body.error || `the capture answered ${res.statusCode}`));
          return;
        }
        resolve(body);
      });
    });
    req.on('error', (err) => {
      reject(new Error(err.code === 'ENOENT' || err.code === 'ECONNREFUSED'
        ? "this session's browser keeps no capture (its agent-base predates network capture)" : `the capture did not answer: ${err.message}`));
    });
  });
}

// withTabNumbers puts the snapshot's tab numbers on entries in place of
// target IDs; an entry of a page that is not one of the session's tabs (a
// context a client created, a tab since closed) has none.
export function withTabNumbers(result, tabs = readTabs()) {
  for (const e of result.entries || []) {
    const n = tabs.order.indexOf(e.tab) + 1;
    if (n > 0) {
      e.tab = n;
    } else {
      delete e.tab;
    }
  }
  return result;
}

// captureAct runs one capture read and returns act's answer.
export async function captureAct(args, { socket = captureSocket(), tabs = readTabs, free = freeBytes, now = Date.now } = {}) {
  const q = new URLSearchParams();
  switch (args.kind) {
    case 'network':
      q.set('after', String(args.after));
      if (args.limit) {
        q.set('limit', String(args.limit));
      }
      if (args.urlContains) {
        q.set('url_contains', args.urlContains);
      }
      if (args.errorsOnly) {
        q.set('errors_only', '1');
      }
      return withTabNumbers(await captureRead(`/network?${q}`, socket), tabs());
    case 'console':
      q.set('after', String(args.after));
      q.set('level', args.level);
      if (args.limit) {
        q.set('limit', String(args.limit));
      }
      return withTabNumbers(await captureRead(`/console?${q}`, socket), tabs());
    case 'network_body':
      return captureRead(`/body?entry=${args.entry}`, socket);
    default: {
      const har = await captureRead('/har', socket);
      const path = args.path || `/workspace/gregale-${now()}.har`;
      const text = JSON.stringify(har);
      const bytes = Buffer.byteLength(text);
      const dir = path.slice(0, path.lastIndexOf('/'));
      mkdirSync(dir, { recursive: true });
      if (free(dir) - bytes < HAR_FREE_RESERVE) {
        throw new Error(`the HAR file (${bytes} bytes) would leave the workspace under ${HAR_FREE_RESERVE >> 20} MiB free`);
      }
      const tmp = `${path}.tmp-${process.pid}`;
      try {
        writeFileSync(tmp, text, { mode: 0o644 });
        renameSync(tmp, path);
      } catch (err) {
        rmSync(tmp, { force: true });
        throw new Error(`the HAR file was not written: ${err.message}`);
      }
      return { path, entries: har.log.entries.length, bytes };
    }
  }
}

// captureActMain is act for a capture read: it reads, never touches a page,
// and runs while a person holds control.
async function captureActMain(argv) {
  let code = 0;
  let began = false;
  let args;
  let timer;
  try {
    args = captureArgs(argv);
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`gregale-browser act ${args.kind}: no answer within ${args.timeout} s`)), args.timeout * 1000);
    });
    recordEvent('action', { action_id: args.actionId, kind: args.kind });
    began = true;
    const out = await Promise.race([captureAct(args), late]);
    // start took typed secrets out of what it read; a second look would
    // break a base64 body.
    process.stdout.write(JSON.stringify(out) + '\n');
  } catch (err) {
    await printFailure(err);
    code = 1;
  } finally {
    clearTimeout(timer);
  }
  if (began) {
    recordEvent('action_end', { action_id: args.actionId, exit_code: code });
  }
  exitAfterFlush(code);
}

// ---- Request control (ADR-20261214102716) ----------------------------------
//
// start applies the session's request rules to every page, iframe and
// worker: when there are rules it turns on Fetch (request stage, every URL)
// and answers each paused request by the first rule that matches it:
// block fails it, modify continues it with header changes or another URL,
// mock fulfils it in the browser after the session's resolver allowed the
// host (§2). Without rules Fetch stays off. The list comes from
// GREGALE_BROWSER_REQUEST_RULES_B64 at boot and from the request_rules
// action over the capture socket, and is kept in the state directory.

export const REQUEST_RULES_ENV = 'GREGALE_BROWSER_REQUEST_RULES_B64';
export const REQUEST_RULE_MOCK_FILE_MAX = 5 << 20;
export const REQUEST_RULE_RESOLVE_CACHE_MS = 30_000;
export const REQUEST_RULE_ANSWER_MS = 5_000;
// FETCH_PATTERNS pauses every request at the request stage.
export const FETCH_PATTERNS = [{ urlPattern: '*', requestStage: 'Request' }];

// ruleGlob compiles a rule's URL glob as Playwright's route globs: ** is
// any run of characters, * any run without a /, everything else literal
// (? included); it matches the whole URL.
export function ruleGlob(glob) {
  if (!glob) {
    return null;
  }
  const esc = (t) => t.replace(/[\\^$.|?+()[\]{}]/g, '\\$&');
  const src = glob.split('**').map((part) => part.split('*').map(esc).join('[^/]*')).join('.*');
  return new RegExp(`^${src}$`, 's');
}

// requestResourceType is Chromium's resource type as a rule names it.
export function requestResourceType(t) {
  const n = String(t || '').toLowerCase();
  return ['document', 'stylesheet', 'image', 'media', 'font', 'script', 'xhr', 'fetch', 'websocket', 'manifest'].includes(n) ? n : 'other';
}

// compileRules readies a rule list for matching. A mock's body_path is read
// when the mock first answers, not here: rules set at create reach the
// browser before the session's files do. Until the file can be read the mock
// answers with an empty body (warn says why, once) and tries again on the
// next request; once read, the body is kept.
export function compileRules(rules, { read = readFileSync, warn = () => {} } = {}) {
  return (Array.isArray(rules) ? rules : []).map((r) => {
    const c = { ...r, re: ruleGlob(r.url), types: r.resource_types?.length ? new Set(r.resource_types) : null,
      methods: r.methods?.length ? new Set(r.methods) : null };
    if (r.action !== 'mock') {
      return c;
    }
    if (r.body_base64 || r.body || !r.body_path) {
      const body = r.body_base64 ? Buffer.from(r.body_base64, 'base64') : Buffer.from(r.body || '', 'utf8');
      c.mockBody = body.toString('base64');
      return c;
    }
    let kept = null;
    let warned = '';
    Object.defineProperty(c, 'mockBody', { enumerable: true, get() {
      if (kept !== null) {
        return kept;
      }
      try {
        if (!uploadPath(r.body_path)) {
          throw new Error('body_path is not under /workspace');
        }
        const body = read(r.body_path);
        if (body.length > REQUEST_RULE_MOCK_FILE_MAX) {
          throw new Error(`body_path is larger than ${REQUEST_RULE_MOCK_FILE_MAX} bytes`);
        }
        kept = body.toString('base64');
        return kept;
      } catch (err) {
        if (err.message !== warned) {
          warned = err.message;
          warn(`request rule ${r.id}: ${err.message}; it answers with an empty body until body_path can be read`);
        }
        return '';
      }
    } });
    return c;
  });
}

// matchRule is the first rule that handles a request, or null.
export function matchRule(compiled, { url, resourceType, method }) {
  const type = requestResourceType(resourceType);
  for (const r of compiled) {
    if ((r.re === null || r.re.test(url)) && (r.types === null || r.types.has(type)) && (r.methods === null || r.methods.has(method))) {
      return r;
    }
  }
  return null;
}

// modifiedHeaders is a request's headers after a modify rule, as
// Fetch.continueRequest takes them.
export function modifiedHeaders(headers, rule) {
  const out = new Map();
  for (const [k, v] of Object.entries(headers || {})) {
    out.set(k.toLowerCase(), { name: k, value: String(v) });
  }
  for (const k of rule.remove_headers || []) {
    out.delete(k.toLowerCase());
  }
  for (const [k, v] of Object.entries(rule.set_headers || {})) {
    out.set(k.toLowerCase(), { name: k, value: v });
  }
  return [...out.values()];
}

// loopbackHost reports whether a URL's host is the session's own loopback.
export function loopbackHost(host) {
  const h = String(host || '').replace(/^\[|\]$/g, '').toLowerCase();
  return h === 'localhost' || h.endsWith('.localhost') || h === '::1' || /^127\.\d+\.\d+\.\d+$/.test(h);
}

// mockAllowed reports whether egress would let a request to url out, so a
// mock may answer it (§2): the loopback always, an address never, a name
// when the session's resolver resolves it. Answers are cached per name.
export function mockGate({ lookup = (h) => import('node:dns').then((d) => d.promises.lookup(h)), now = Date.now,
  ttl = REQUEST_RULE_RESOLVE_CACHE_MS } = {}) {
  const cache = new Map();
  return async (url) => {
    let host;
    try {
      host = new URL(url).hostname;
    } catch {
      return false;
    }
    if (loopbackHost(host)) {
      return true;
    }
    if (net.isIP(host.replace(/^\[|\]$/g, ''))) {
      return false;
    }
    const hit = cache.get(host);
    if (hit && now() - hit.at < ttl) {
      return hit.ok;
    }
    const ok = await lookup(host).then(() => true, () => false);
    cache.set(host, { ok, at: now() });
    if (cache.size > 1000) {
      cache.delete(cache.keys().next().value);
    }
    return ok;
  };
}

function rulesFile(dir = stateDir()) {
  return join(dir, 'request-rules.json');
}

// requestRulesFromEnv is the create-time rule list, revision 0.
// requestRulesFromEnv reads {revision, rules} from the environment; the
// browser starts at that revision, so an older live change cannot replace
// the rules it started with.
export function requestRulesFromEnv(env = process.env) {
  const raw = env[REQUEST_RULES_ENV];
  if (!raw) {
    return { rules: [], revision: 0 };
  }
  try {
    const v = JSON.parse(Buffer.from(raw, 'base64').toString('utf8'));
    if (v && Array.isArray(v.rules) && Number.isInteger(v.revision) && v.revision >= 0) {
      return { rules: v.rules, revision: v.revision };
    }
  } catch {
    // Reported below.
  }
  console.error(`gregale-browser: ${REQUEST_RULES_ENV} is not {revision, rules}; the session runs without request rules`);
  return { rules: [], revision: 0 };
}

// requestRuleStore holds the session's rules, their hits and the CDP
// sessions Fetch is turned on for.
export function requestRuleStore({ rules = [], revision = 0, dir = null, gate = mockGate(), warn = () => {},
  compile = compileRules, signer = null } = {}) {
  let list = rules;
  let rev = revision;
  let compiled = compile(list, { warn });
  const hits = new Map();
  const sessions = new Map(); // CDP session id -> send
  if (dir) {
    try {
      const kept = JSON.parse(readFileSync(rulesFile(dir), 'utf8'));
      if (Number.isInteger(kept.revision) && kept.revision >= rev && Array.isArray(kept.rules)) {
        list = kept.rules;
        rev = kept.revision;
        compiled = compile(list, { warn });
      }
    } catch {
      // No rules kept yet.
    }
  }
  const fetching = () => compiled.length > 0 || signer !== null;
  const fetchCommand = () => (fetching() ? ['Fetch.enable', { patterns: FETCH_PATTERNS }] : ['Fetch.disable', {}]);
  const store = {
    get active() {
      return compiled.length > 0;
    },
    get revision() {
      return rev;
    },
    // pageCommands are what a newly attached page, iframe or worker runs.
    pageCommands() {
      return fetching() ? [fetchCommand()] : [];
    },
    attach(sessionId, send) {
      sessions.set(sessionId, send);
    },
    // reset forgets a closed browser connection's sessions.
    reset() {
      sessions.clear();
    },
    detach(sessionId) {
      sessions.delete(sessionId);
    },
    view() {
      return { revision: rev, rules: list, hits: list.map((r) => ({ id: r.id, hits: hits.get(r.id) || 0 })) };
    },
    // set replaces the list unless revision is older than the one held. A
    // resync (a session restored from a capture) replaces it whatever
    // revision the restored browser held.
    async set(rules, revision, { resync = false } = {}) {
      if (!Number.isInteger(revision) || (revision < rev && !resync)) {
        return store.view();
      }
      const next = compile(rules, { warn });
      list = rules;
      rev = revision;
      compiled = next;
      if (dir) {
        writeFileSync(rulesFile(dir), JSON.stringify({ revision: rev, rules: list }), { mode: 0o600 });
      }
      const [m, p] = fetchCommand();
      await Promise.all([...sessions].map(([s, send]) => withinMs(send(m, p, s).catch(() => {}), REQUEST_RULE_ANSWER_MS)));
      return store.view();
    },
    // decide is what start does with a paused request: [command, params,
    // rule id, handled], handled being blocked, modified, mocked,
    // mock_refused or '' when no rule matched.
    async decide(p) {
      const answer = await store.byRules(p);
      return signer && answer[0] === 'Fetch.continueRequest' ? [answer[0], await signer.sign(p, answer[1]), answer[2], answer[3]] : answer;
    },
    async byRules(p) {
      const req = p.request || {};
      const url = `${req.url || ''}${req.urlFragment || ''}`;
      const rule = matchRule(compiled, { url, resourceType: p.resourceType, method: req.method || 'GET' });
      if (!rule) {
        return ['Fetch.continueRequest', { requestId: p.requestId }, '', ''];
      }
      hits.set(rule.id, (hits.get(rule.id) || 0) + 1);
      switch (rule.action) {
        case 'block':
          return ['Fetch.failRequest', { requestId: p.requestId, errorReason: 'BlockedByClient' }, rule.id, 'blocked'];
        case 'modify': {
          const params = { requestId: p.requestId, headers: modifiedHeaders(req.headers, rule) };
          if (rule.redirect_url) {
            params.url = rule.redirect_url;
          }
          return ['Fetch.continueRequest', params, rule.id, 'modified'];
        }
        default:
          if (!(await gate(url))) {
            return ['Fetch.failRequest', { requestId: p.requestId, errorReason: 'NameNotResolved' }, rule.id, 'mock_refused'];
          }
          return ['Fetch.fulfillRequest', { requestId: p.requestId, responseCode: rule.status || 200,
            responseHeaders: Object.entries(rule.headers || {}).map(([name, value]) => ({ name, value })), body: rule.mockBody }, rule.id, 'mocked'];
      }
    },
  };
  return store;
}

// SIGNATURE_HEADERS are what a signed request carries (RFC 9421, Web Bot
// Auth).
const SIGNATURE_HEADERS = ['signature-agent', 'signature-input', 'signature'];
// REQUEST_SIGNATURE_REUSE_MS is how long one signature serves its site: well
// inside its life, so the request arrives with it still good.
export const REQUEST_SIGNATURE_REUSE_MS = 60_000;
const REQUEST_SIGNATURE_WAIT_MS = 2_000;
const REQUEST_SIGNATURE_CLI = '/run/faas/cli-bin/gregale';

// hostSignature asks the host for a site's signature. The key never enters
// the sandbox.
function hostSignature(authority) {
  return new Promise((resolve, reject) => {
    execFile(REQUEST_SIGNATURE_CLI, ['--json', 'sign-request', '--authority', authority],
      { timeout: REQUEST_SIGNATURE_WAIT_MS, encoding: 'utf8' }, (err, stdout, stderr) => {
        if (err) {
          reject(new Error(String(stderr || err.message).trim()));
          return;
        }
        try {
          const s = JSON.parse(stdout).signed_request;
          resolve({ 'Signature-Agent': s.signature_agent, 'Signature-Input': s.signature_input, Signature: s.signature });
        } catch (e) {
          reject(e);
        }
      });
  });
}

function originOf(url) {
  try {
    return new URL(url).origin;
  } catch {
    return '';
  }
}

// requestSigner puts Gregale's signature on a session's requests
// (ADR-20261226130000): https pages, and what they load from their own
// origin. A header on a request to another origin would make the browser ask
// that site first (CORS), so those go unsigned. So does everything while the
// host has no signature to give: a page never waits for one longer than
// REQUEST_SIGNATURE_WAIT_MS, and a site that failed is asked again after
// REQUEST_SIGNATURE_RETRY_MS.
const REQUEST_SIGNATURE_RETRY_MS = 10_000;
export function requestSigner({ ask = hostSignature, now = Date.now, warn = (m) => console.error(m) } = {}) {
  const held = new Map(); // authority -> { until, headers: Promise }
  let warned = false;
  const signature = (authority) => {
    const hit = held.get(authority);
    if (hit && now() < hit.until) {
      return hit.headers;
    }
    const entry = { until: now() + REQUEST_SIGNATURE_REUSE_MS };
    entry.headers = ask(authority).catch((err) => {
      entry.until = now() + REQUEST_SIGNATURE_RETRY_MS;
      if (!warned) {
        warned = true;
        warn(`gregale-browser: requests go unsigned: ${err.message}`);
      }
      return null;
    });
    held.delete(authority);
    held.set(authority, entry);
    if (held.size > 200) {
      held.delete(held.keys().next().value);
    }
    return entry.headers;
  };
  return {
    // sign is a Fetch.continueRequest's params with the signature added.
    async sign(paused, params) {
      const req = paused.request || {};
      let to;
      try {
        to = new URL(params.url || req.url);
      } catch {
        return params;
      }
      const headers = params.headers || Object.entries(req.headers || {}).map(([name, value]) => ({ name, value: String(value) }));
      const named = (name) => headers.find((h) => h.name.toLowerCase() === name)?.value;
      if (to.protocol !== 'https:' || SIGNATURE_HEADERS.some((name) => named(name) !== undefined) ||
        (paused.resourceType !== 'Document' && originOf(named('referer')) !== to.origin)) {
        return params;
      }
      const signed = await signature(to.host);
      return signed ? { ...params, headers: [...headers, ...Object.entries(signed).map(([name, value]) => ({ name, value }))] } : params;
    },
  };
}

// requestSignerFromEnv is start's signer when vmmd put
// GREGALE_BROWSER_SIGNED_REQUESTS=1 in its command, for a session created
// with signed_requests.
export function requestSignerFromEnv(env = process.env) {
  return env.GREGALE_BROWSER_SIGNED_REQUESTS === '1' ? requestSigner() : null;
}

// watchRequestRules answers every paused request on a browser connection
// by rules. A request not answered within REQUEST_RULE_ANSWER_MS is let go
// untouched (§4); capture learns which rule handled a request.
export function watchRequestRules(cdp, rules, capture) {
  cdp.on('Fetch.requestPaused', (p, s) => {
    const answer = rules.decide(p).catch(() => ['Fetch.continueRequest', { requestId: p.requestId }, '', '']);
    const answered = answer.then(([m, params, id, handled]) => {
      if (handled && p.networkId) {
        capture?.handled?.(`${s || ''}:${p.networkId}`, id, handled);
      }
      return cdp.send(m, params, s).then(() => true);
    });
    // Not answered in time, or the answer was refused: let it go untouched
    // (a second answer to one Chromium already took is refused, harmlessly).
    withinMs(answered, REQUEST_RULE_ANSWER_MS).then((ok) => ok === true, () => false).then((ok) => {
      if (!ok) {
        cdp.send('Fetch.continueRequest', { requestId: p.requestId }, s).catch(() => {});
      }
    });
  });
}

// requestRulesRoute answers the capture socket's rules requests: GET
// /request-rules, and POST /request-rules with {revision, rules, resync}.
export async function requestRulesRoute(rules, method, path, body) {
  if (path !== '/request-rules') {
    return undefined;
  }
  if (method !== 'POST') {
    return rules.view();
  }
  const v = JSON.parse(body || '{}');
  if (!Array.isArray(v.rules) || !Number.isInteger(v.revision)) {
    throw new Error('request rules are {revision, rules}');
  }
  return rules.set(v.rules, v.revision, { resync: v.resync === true });
}

// readRequestBody reads a capture socket request's body, at most 1 MiB.
function readRequestBody(req, max = 1 << 20) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let n = 0;
    req.on('data', (c) => {
      n += c.length;
      if (n > max) {
        reject(new Error('the request body is too large'));
        req.destroy();
        return;
      }
      chunks.push(c);
    });
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
    req.on('error', reject);
  });
}

// captureWrite POSTs a JSON body to the capture socket.
export function captureWrite(path, body, socket = captureSocket()) {
  return new Promise((resolve, reject) => {
    const data = Buffer.from(JSON.stringify(body));
    const req = http.request({ socketPath: socket, path, method: 'POST', headers: { 'content-type': 'application/json', 'content-length': data.length } }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        let out;
        try {
          out = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        } catch {
          reject(new Error('the capture answered with something that is not JSON'));
          return;
        }
        if (res.statusCode !== 200) {
          reject(new Error(out.error || `the capture answered ${res.statusCode}`));
          return;
        }
        resolve(out);
      });
    });
    req.on('error', (err) => reject(err));
    req.end(data);
  });
}

// requestRulesArgs reads act request_rules' flags: --get, or --revision N
// and --rules-b64 (the list as base64 JSON).
export function requestRulesArgs(argv) {
  if (argv[0] !== 'request_rules') {
    throw new Error('gregale-browser act: kind must be request_rules');
  }
  const out = { get: false, revision: undefined, rules: undefined, resync: false };
  for (let i = 1; i < argv.length; i++) {
    switch (argv[i]) {
      case '--get':
        out.get = true;
        break;
      case '--resync':
        out.resync = true;
        break;
      case '--revision':
        out.revision = Number(argv[++i]);
        break;
      case '--rules-b64': {
        const v = JSON.parse(Buffer.from(argv[++i] || '', 'base64').toString('utf8'));
        if (!Array.isArray(v)) {
          throw new Error('gregale-browser act request_rules: --rules-b64 is a JSON list');
        }
        out.rules = v;
        break;
      }
      case '--action-id':
      case '--timeout':
      case '--max-chars':
        i++;
        break;
      default:
        throw new Error(`gregale-browser act request_rules: unknown flag ${argv[i]}`);
    }
  }
  if (!out.get && (!Number.isInteger(out.revision) || out.revision < 1 || out.rules === undefined)) {
    throw new Error('gregale-browser act request_rules: --get, or --revision N and --rules-b64');
  }
  return out;
}

async function requestRulesMain(argv) {
  try {
    const args = requestRulesArgs(argv);
    const out = args.get ? await captureRead('/request-rules')
      : await captureWrite('/request-rules', { revision: args.revision, rules: args.rules, resync: args.resync });
    process.stdout.write(JSON.stringify(out) + '\n');
    exitAfterFlush(0);
    return;
  } catch (err) {
    console.log(/ENOENT|ECONNREFUSED|no such capture read/.test(err.message)
      ? "this session's browser predates request rules; create a new session" : err.message);
    process.exit(err.message.includes('no such capture read') ? 3 : 1);
  }
}

// ---- Storage state: import and export logins (ADR-20261206194509) ----------
//
// act storage_state_import loads a Playwright storageState file from
// /workspace into the default context: cookies over the browser target,
// localStorage per origin in a background tab whose requests are answered
// inside the browser, so nothing reaches the network. act
// storage_state_export writes the same format back. Gregale never holds the
// file: it moves in and out of /workspace through the files API.

// STORAGE_STATE_KINDS are act's storage state kinds, as
// api.SandboxBrowserStorageStateKinds.
export const STORAGE_STATE_KINDS = ['storage_state_import', 'storage_state_export'];
// The limits, as api.SandboxBrowserStorageState*Max.
export const STORAGE_STATE_MAX_BYTES = 4 << 20;
export const STORAGE_STATE_COOKIES_MAX = 3000;
export const STORAGE_STATE_ORIGINS_MAX = 200;
export const STORAGE_STATE_DEFAULT_PATH = '/workspace/storage-state.json';
// STORAGE_STATE_PAGE is the path the background tab opens on each origin;
// the network capture leaves its requests out.
export const STORAGE_STATE_PAGE = '/.gregale-storage-state';
// ORIGINS_SEEN_MAX bounds the origins start remembers for an export.
export const ORIGINS_SEEN_MAX = 1000;

// storageStatePageURL reports whether u is the storage state tab's page.
export function storageStatePageURL(u) {
  try {
    return new URL(u).pathname === STORAGE_STATE_PAGE;
  } catch {
    return false;
  }
}
const COOKIE_SAME_SITE = ['Strict', 'Lax', 'None'];

// storageStateArgs reads a storage state action's flags.
export function storageStateArgs(argv) {
  const kind = argv[0];
  if (!STORAGE_STATE_KINDS.includes(kind)) {
    throw new Error(`gregale-browser act: kind must be one of ${STORAGE_STATE_KINDS.join(', ')}`);
  }
  const out = { kind, timeout: 30, remove: false };
  const flags = argv.slice(1);
  for (let i = 0; i < flags.length; i++) {
    const flag = flags[i];
    if (flag === '--remove') {
      out.remove = true;
      continue;
    }
    const raw = flags[++i];
    switch (flag) {
      case '--path':
        if (!uploadPath(raw)) {
          throw new Error('gregale-browser act: --path must be a clean path of a file under /workspace');
        }
        out.path = raw;
        break;
      case '--timeout': {
        const v = Number(raw);
        if (!Number.isInteger(v) || v < 1) {
          throw new Error('gregale-browser act: --timeout needs a positive integer');
        }
        out.timeout = v;
        break;
      }
      case '--action-id':
        if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(raw || '')) {
          throw new Error('gregale-browser act: --action-id must be a UUID');
        }
        out.actionId = raw;
        break;
      case '--max-chars':
        break;
      default:
        throw new Error(`gregale-browser act: unknown flag ${flag}`);
    }
  }
  if (kind === 'storage_state_import' && !out.path) {
    throw new Error('gregale-browser act storage_state_import: missing --path');
  }
  if (kind === 'storage_state_export' && out.remove) {
    throw new Error('gregale-browser act: --remove goes with storage_state_import');
  }
  return out;
}

// webOrigin is u's origin when it is an http(s) URL, else ''.
export function webOrigin(u) {
  try {
    const url = new URL(u);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.origin : '';
  } catch {
    return '';
  }
}

// bareOrigin reports whether u names an origin alone: no path beyond "/",
// query or fragment. https://e.com:443 is https://e.com.
function bareOrigin(u) {
  try {
    const url = new URL(u);
    return url.pathname === '/' && !url.search && !url.hash && !url.username && !url.password;
  } catch {
    return false;
  }
}

// parseStorageState reads a storageState file's text into CDP cookies and
// localStorage per origin. Expired and malformed cookies are skipped, not
// fatal; too many of either, or a file that is not one, is refused.
export function parseStorageState(text, now = Date.now()) {
  if (Buffer.byteLength(text) > STORAGE_STATE_MAX_BYTES) {
    throw new Error(`the storage state is over ${STORAGE_STATE_MAX_BYTES >> 20} MiB`);
  }
  let doc;
  try {
    doc = JSON.parse(text);
  } catch {
    throw new Error('the storage state is not JSON');
  }
  if (!doc || typeof doc !== 'object' || Array.isArray(doc)) {
    throw new Error('the storage state is not a Playwright storageState object');
  }
  const rawCookies = doc.cookies ?? [];
  const rawOrigins = doc.origins ?? [];
  if (!Array.isArray(rawCookies) || !Array.isArray(rawOrigins)) {
    throw new Error('the storage state\'s cookies and origins must be lists');
  }
  if (rawCookies.length > STORAGE_STATE_COOKIES_MAX) {
    throw new Error(`the storage state has ${rawCookies.length} cookies; at most ${STORAGE_STATE_COOKIES_MAX}`);
  }
  if (rawOrigins.length > STORAGE_STATE_ORIGINS_MAX) {
    throw new Error(`the storage state has ${rawOrigins.length} origins; at most ${STORAGE_STATE_ORIGINS_MAX}`);
  }
  const cookies = [];
  let skipped = 0;
  for (const c of rawCookies) {
    const cookie = cdpCookie(c, now);
    if (cookie) {
      cookies.push(cookie);
    } else {
      skipped++;
    }
  }
  const byOrigin = new Map();
  for (const o of rawOrigins) {
    const origin = o && typeof o.origin === 'string' && bareOrigin(o.origin) ? webOrigin(o.origin) : '';
    if (!origin || !Array.isArray(o.localStorage)) {
      throw new Error(`the storage state's origin ${JSON.stringify(o && o.origin)} is not an http(s) origin with a localStorage list`);
    }
    const items = byOrigin.get(origin) || [];
    for (const it of o.localStorage) {
      if (!it || typeof it.name !== 'string' || typeof it.value !== 'string') {
        throw new Error(`a localStorage item of ${origin} needs a string name and value`);
      }
      items.push([it.name, it.value]);
    }
    byOrigin.set(origin, items);
  }
  return { cookies, origins: [...byOrigin].map(([origin, items]) => ({ origin, items })), skipped };
}

// cdpCookie is a storageState cookie as Storage.setCookies takes it, or
// null for one that is expired or malformed.
export function cdpCookie(c, now = Date.now()) {
  if (!c || typeof c.name !== 'string' || typeof c.value !== 'string' || typeof c.domain !== 'string' || c.domain === '') {
    return null;
  }
  const out = { name: c.name, value: c.value, domain: c.domain, path: typeof c.path === 'string' && c.path ? c.path : '/',
    secure: c.secure === true, httpOnly: c.httpOnly === true };
  if (COOKIE_SAME_SITE.includes(c.sameSite)) {
    out.sameSite = c.sameSite;
  }
  if (typeof c.expires === 'number' && c.expires > 0) {
    if (c.expires * 1000 <= now) {
      return null;
    }
    out.expires = c.expires;
  }
  return out;
}

// storageStateCookie is a CDP cookie as storageState writes it.
export function storageStateCookie(c) {
  return { name: c.name, value: c.value, domain: c.domain, path: c.path || '/',
    expires: c.session || !(c.expires > 0) ? -1 : c.expires, httpOnly: c.httpOnly === true, secure: c.secure === true,
    sameSite: COOKIE_SAME_SITE.includes(c.sameSite) ? c.sameSite : 'Lax' };
}

// exportOrigins are the origins an export reads localStorage from: those
// the session's pages visited, then each cookie domain's https origin, at
// most max.
export function exportOrigins(seen, cookies, max = STORAGE_STATE_ORIGINS_MAX) {
  const out = new Set();
  for (const o of seen) {
    const origin = webOrigin(o);
    if (origin) {
      out.add(origin);
    }
  }
  for (const c of cookies) {
    const host = String(c.domain || '').replace(/^\./, '');
    const origin = host ? webOrigin(`https://${host}`) : '';
    if (origin) {
      out.add(origin);
    }
  }
  return [...out].slice(0, max);
}

// originTab runs fn(at) with a background tab of the default context whose
// requests are all answered inside the browser with an empty page: at(origin)
// opens the origin in it and evaluates an expression there. The tab is
// closed afterwards.
// openOriginTab is the tab originTab has open, so an action that runs out
// of time closes it before it exits.
let openOriginTab = null;

async function closeOriginTab() {
  const tab = openOriginTab;
  openOriginTab = null;
  if (tab) {
    await tab.cdp.send('Target.closeTarget', { targetId: tab.targetId }).catch(() => {});
    tab.ws.close();
  }
}

async function originTab(fn) {
  const version = await cdpJSON(CDP_PORT, 'GET', '/json/version');
  const ws = await connect(version);
  const cdp = cdpSession(ws);
  let targetId = '';
  try {
    ({ targetId } = await cdp.send('Target.createTarget', { url: 'about:blank', background: true }));
    openOriginTab = { cdp, ws, targetId };
    const { sessionId } = await cdp.send('Target.attachToTarget', { targetId, flatten: true });
    // An origin's service worker would answer the navigation itself, past
    // Fetch, and run the site's code in this tab.
    await cdp.send('Network.enable', {}, sessionId).catch(() => {});
    await cdp.send('Network.setBypassServiceWorker', { bypass: true }, sessionId);
    const body = Buffer.from('<!doctype html><title>gregale</title>').toString('base64');
    cdp.on('Fetch.requestPaused', (p, s) => {
      if (s === sessionId) {
        cdp.send('Fetch.fulfillRequest', { requestId: p.requestId, responseCode: 200,
          responseHeaders: [{ name: 'Content-Type', value: 'text/html' }], body }, s).catch(() => {});
      }
    });
    await cdp.send('Fetch.enable', { patterns: [{ urlPattern: '*' }] }, sessionId);
    await cdp.send('Runtime.runIfWaitingForDebugger', {}, sessionId).catch(() => {});
    const evaluate = async (expression) => {
      const r = await cdp.send('Runtime.evaluate', { expression, returnByValue: true }, sessionId);
      if (r.exceptionDetails) {
        throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text || 'the script failed');
      }
      return r.result.value;
    };
    const at = async (origin, expression) => {
      await cdp.send('Page.navigate', { url: origin + STORAGE_STATE_PAGE }, sessionId);
      const until = Date.now() + 5_000;
      while ((await evaluate('location.origin').catch(() => '')) !== origin) {
        if (Date.now() > until) {
          throw new Error(`${origin} did not open in the storage state tab`);
        }
        await new Promise((r) => setTimeout(r, 25));
      }
      return evaluate(expression);
    };
    return await fn(at, cdp);
  } finally {
    if (openOriginTab?.targetId === targetId) {
      openOriginTab = null;
    }
    if (targetId) {
      await cdp.send('Target.closeTarget', { targetId }).catch(() => {});
    }
    ws.close();
  }
}

// STORAGE_STATE_MARGIN_MS is the part of an action's timeout a storage
// state action keeps for writing its answer: the per-origin work stops
// before it, and an export answers the origins it read.
export const STORAGE_STATE_MARGIN_MS = 5_000;

// storageStateDeadline is when a storage state action's per-origin work
// stops, for a timeout of seconds.
export function storageStateDeadline(seconds, now = Date.now()) {
  return now + Math.max(1_000, seconds * 1000 - STORAGE_STATE_MARGIN_MS);
}

// setCookies sets cookies on the default context, one at a time when the
// batch is refused, and answers how many were set.
async function setCookies(cdp, cookies) {
  if (cookies.length === 0) {
    return 0;
  }
  try {
    await cdp.send('Storage.setCookies', { cookies });
    return cookies.length;
  } catch {
    let set = 0;
    for (const c of cookies) {
      set += await cdp.send('Storage.setCookies', { cookies: [c] }).then(() => 1, () => 0);
    }
    return set;
  }
}

// storageStateImport loads the file at args.path, removing it afterwards
// when args.remove asks.
export async function storageStateImport(args) {
  let text;
  try {
    const size = statSync(args.path).size;
    if (size > STORAGE_STATE_MAX_BYTES) {
      throw new Error(`the storage state is ${size} bytes; at most ${STORAGE_STATE_MAX_BYTES >> 20} MiB`);
    }
    text = readFileSync(args.path, 'utf8');
  } catch (err) {
    throw new Error(err.code === 'ENOENT' ? `${args.path} does not exist` : err.message);
  } finally {
    if (args.remove) {
      rmSync(args.path, { force: true });
    }
  }
  const state = parseStorageState(text);
  const deadline = args.deadline ?? storageStateDeadline(args.timeout ?? 30);
  return originTab(async (at, cdp) => {
    const set = await setCookies(cdp, state.cookies);
    let origins = 0;
    for (const o of state.origins) {
      if (Date.now() > deadline) {
        break;
      }
      await at(o.origin, `(() => { for (const [k, v] of ${JSON.stringify(o.items)}) localStorage.setItem(k, v); return true; })()`);
      origins++;
    }
    const out = { cookies: set, origins, skipped: state.skipped + state.cookies.length - set };
    if (origins < state.origins.length) {
      out.origins_left = state.origins.length - origins;
    }
    return out;
  });
}

// storageStateExport writes the default context's cookies and localStorage
// to args.path, mode 0600.
export async function storageStateExport(args, { socket = captureSocket() } = {}) {
  const path = args.path || STORAGE_STATE_DEFAULT_PATH;
  const seen = await captureRead('/origins', socket).then((r) => r.origins || [], () => []);
  const deadline = args.deadline ?? storageStateDeadline(args.timeout ?? 30);
  let left = 0;
  const doc = await originTab(async (at, cdp) => {
    const cookies = ((await cdp.send('Storage.getCookies', {})).cookies || []).slice(0, STORAGE_STATE_COOKIES_MAX);
    const origins = [];
    const todo = exportOrigins(seen, cookies);
    for (const [i, origin] of todo.entries()) {
      if (Date.now() > deadline) {
        left = todo.length - i;
        break;
      }
      const items = await at(origin, 'Object.entries(localStorage)').catch(() => []);
      if (Array.isArray(items) && items.length > 0) {
        origins.push({ origin, localStorage: items.map(([name, value]) => ({ name, value })) });
      }
    }
    return { cookies: cookies.map(storageStateCookie), origins };
  });
  const text = JSON.stringify(doc, null, 2);
  const bytes = Buffer.byteLength(text);
  if (bytes > STORAGE_STATE_MAX_BYTES) {
    throw new Error(`the storage state is ${bytes} bytes; at most ${STORAGE_STATE_MAX_BYTES >> 20} MiB`);
  }
  mkdirSync(path.slice(0, path.lastIndexOf('/')), { recursive: true });
  const tmp = `${path}.tmp-${process.pid}`;
  try {
    writeFileSync(tmp, text, { mode: 0o600 });
    renameSync(tmp, path);
  } catch (err) {
    rmSync(tmp, { force: true });
    throw new Error(`the storage state was not written: ${err.message}`);
  }
  const out = { path, cookies: doc.cookies.length, origins: doc.origins.length, bytes };
  if (left > 0) {
    // The pages visited first; what is left are older visits and cookie
    // domains (exportOrigins).
    out.origins_left = left;
  }
  return out;
}

// storageStateActMain is act for a storage state kind.
async function storageStateActMain(argv) {
  let code = 0;
  let began = false;
  let args;
  let timer;
  try {
    args = storageStateArgs(argv);
    if (!(await waitFor(CDP_PORT, 2))) {
      throw new Error('the session browser is not running');
    }
    if (heldControl()) {
      if (args.remove) {
        rmSync(args.path, { force: true });
      }
      console.log('a person is controlling this browser in its live view; try again after they hand back');
      process.exit(ACT_HUMAN_CONTROL);
    }
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`gregale-browser act ${args.kind}: no answer within ${args.timeout} s`)), args.timeout * 1000);
    });
    recordEvent('action', { action_id: args.actionId, kind: args.kind });
    began = true;
    args.deadline = storageStateDeadline(args.timeout);
    const out = await Promise.race([args.kind === 'storage_state_import' ? storageStateImport(args) : storageStateExport(args), late]);
    recordEvent('storage_state', { action_id: args.actionId, kind: args.kind, cookies: out.cookies, origins: out.origins });
    await printAnswer(out);
  } catch (err) {
    await printFailure(err);
    code = 1;
  } finally {
    clearTimeout(timer);
    await closeOriginTab();
  }
  if (began) {
    recordEvent('action_end', { action_id: args.actionId, exit_code: code });
  }
  exitAfterFlush(code);
}

// --- PDFs (ADR-20261208072512 §2) -------------------------------------------
//
// act pdf prints the active tab with Page.printToPDF, Playwright's
// page.pdf(), into a /workspace file; vmmd keeps a copy of it.

// PDF_MAX_BYTES is api.SandboxBrowserPDFMaxBytes; PDF_TEMPLATE_MAX_CHARS
// api.SandboxBrowserPDFTemplateMaxChars.
export const PDF_MAX_BYTES = 25 << 20;
export const PDF_TEMPLATE_MAX_CHARS = 16_384;
// PDF_FORMATS are Playwright's paper formats, width x height in inches.
export const PDF_FORMATS = {
  Letter: [8.5, 11], Legal: [8.5, 14], Tabloid: [11, 17], Ledger: [17, 11],
  A0: [33.1, 46.8], A1: [23.4, 33.1], A2: [16.54, 23.4], A3: [11.7, 16.54], A4: [8.27, 11.7], A5: [5.83, 8.27], A6: [4.13, 5.83],
};
const PDF_LENGTH = /^(\d{1,4}(\.\d{1,4})?|\.\d{1,4})(px|in|cm|mm)?$/;
const PDF_PAGE_RANGES = /^\s*\d{1,5}\s*(-\s*\d{0,5}\s*)?(,\s*\d{1,5}\s*(-\s*\d{0,5}\s*)?)*$/;

// pdfPageRanges says whether s is page_ranges Chromium prints, as
// api.ValidateSandboxBrowserPDF: the syntax, pages from 1, and no range
// that ends before it starts.
export function pdfPageRanges(s) {
  if (typeof s !== 'string' || s.length > 200 || !PDF_PAGE_RANGES.test(s)) {
    return false;
  }
  return s.split(',').every((part) => {
    const [from, to] = part.split('-').map((v) => v.trim());
    const first = Number(from);
    return first >= 1 && (to === undefined || to === '' || Number(to) >= first);
  });
}

// pdfInches is a CSS length as Page.printToPDF takes it, in inches; a bare
// number is pixels, as Playwright reads it.
export function pdfInches(v) {
  const m = PDF_LENGTH.exec(String(v));
  if (!m) {
    throw new Error(`gregale-browser act pdf: ${JSON.stringify(v)} is not a length such as 1cm, 0.5in, 10mm or 20px`);
  }
  const n = Number(m[1]);
  switch (m[3]) {
    case 'in':
      return n;
    case 'cm':
      return n / 2.54;
    case 'mm':
      return n / 25.4;
    default:
      return n / 96;
  }
}

// pdfArgs reads act pdf's flags: --path, --timeout, --action-id, and the
// print options as one JSON object after --.
export function pdfArgs(argv) {
  if (argv[0] !== 'pdf') {
    throw new Error('gregale-browser act: kind must be pdf');
  }
  const rest = argv.slice(1);
  const dash = rest.indexOf('--');
  const flags = dash >= 0 ? rest.slice(0, dash) : rest;
  const out = { kind: 'pdf', timeout: 30, path: PDF_DEFAULT_PATH, options: {} };
  for (let i = 0; i < flags.length; i++) {
    const flag = flags[i];
    const raw = flags[++i];
    switch (flag) {
      case '--path':
        if (!uploadPath(raw) || raw.startsWith('/workspace/.gregale-')) {
          throw new Error('gregale-browser act: --path must be a clean path of a file under /workspace');
        }
        out.path = raw;
        break;
      case '--timeout': {
        const v = Number(raw);
        if (!Number.isInteger(v) || v < 1) {
          throw new Error('gregale-browser act: --timeout needs a positive integer');
        }
        out.timeout = v;
        break;
      }
      case '--action-id':
        if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(raw || '')) {
          throw new Error('gregale-browser act: --action-id must be a UUID');
        }
        out.actionId = raw;
        break;
      case '--max-chars':
        break;
      default:
        throw new Error(`gregale-browser act: unknown flag ${flag}`);
    }
  }
  if (dash >= 0) {
    let opts;
    try {
      opts = JSON.parse(rest[dash + 1] ?? '{}');
    } catch {
      throw new Error('gregale-browser act pdf: the options are not JSON');
    }
    if (!opts || typeof opts !== 'object' || Array.isArray(opts)) {
      throw new Error('gregale-browser act pdf: the options must be a JSON object');
    }
    out.options = opts;
  }
  out.params = pdfParams(out.options);
  return out;
}

// PDF_DEFAULT_PATH is api.SandboxBrowserPDFDefaultPath.
export const PDF_DEFAULT_PATH = '/workspace/page.pdf';

// pdfParams are Page.printToPDF's for Playwright-style options in snake
// case, checked as api.ValidateSandboxBrowserPDF checks them.
export function pdfParams(o) {
  const params = { landscape: o.landscape === true, displayHeaderFooter: o.display_header_footer === true,
    printBackground: o.print_background === true, scale: 1, paperWidth: 8.5, paperHeight: 11,
    marginTop: 0, marginRight: 0, marginBottom: 0, marginLeft: 0, pageRanges: '', headerTemplate: '', footerTemplate: '',
    preferCSSPageSize: o.prefer_css_page_size === true, generateTaggedPDF: o.tagged === true,
    generateDocumentOutline: o.outline === true, transferMode: 'ReturnAsStream' };
  if (o.format !== undefined) {
    if (!Object.hasOwn(PDF_FORMATS, o.format)) {
      throw new Error(`gregale-browser act pdf: format must be one of ${Object.keys(PDF_FORMATS).join(', ')}`);
    }
    [params.paperWidth, params.paperHeight] = PDF_FORMATS[o.format];
  }
  if ((o.width === undefined) !== (o.height === undefined)) {
    throw new Error('gregale-browser act pdf: width and height go together');
  }
  if (o.width !== undefined) {
    params.paperWidth = pdfInches(o.width);
    params.paperHeight = pdfInches(o.height);
    if (!(params.paperWidth > 0 && params.paperHeight > 0)) {
      throw new Error('gregale-browser act pdf: width and height must be more than 0');
    }
  }
  if (o.scale !== undefined) {
    if (typeof o.scale !== 'number' || o.scale < 0.1 || o.scale > 2) {
      throw new Error('gregale-browser act pdf: scale must be 0.1 to 2');
    }
    params.scale = o.scale;
  }
  if (o.page_ranges !== undefined) {
    if (!pdfPageRanges(o.page_ranges)) {
      throw new Error('gregale-browser act pdf: page_ranges is page numbers and ranges such as 1-5, 8, 11-13');
    }
    params.pageRanges = o.page_ranges.replace(/\s+/g, '');
  }
  const m = o.margin || {};
  for (const [side, key] of [['top', 'marginTop'], ['right', 'marginRight'], ['bottom', 'marginBottom'], ['left', 'marginLeft']]) {
    if (m[side] !== undefined && m[side] !== '') {
      params[key] = pdfInches(m[side]);
    }
  }
  for (const [name, key] of [['header_template', 'headerTemplate'], ['footer_template', 'footerTemplate']]) {
    if (o[name] !== undefined) {
      if (typeof o[name] !== 'string' || [...o[name]].length > PDF_TEMPLATE_MAX_CHARS) {
        throw new Error(`gregale-browser act pdf: ${name} is at most ${PDF_TEMPLATE_MAX_CHARS} characters`);
      }
      params[key] = o[name];
    }
  }
  return params;
}

// readPDFStream reads a printToPDF stream, at most max bytes in all; it
// closes the stream either way.
export async function readPDFStream(cdp, handle, max = PDF_MAX_BYTES) {
  const chunks = [];
  let bytes = 0;
  try {
    for (;;) {
      const r = await cdp.send('IO.read', { handle, size: 1 << 20 });
      const chunk = Buffer.from(r.data || '', r.base64Encoded ? 'base64' : 'utf8');
      bytes += chunk.length;
      if (bytes > max) {
        throw new Error(`the PDF is over ${max >> 20} MiB; print fewer pages (page_ranges) or at a smaller scale`);
      }
      chunks.push(chunk);
      if (r.eof) {
        return Buffer.concat(chunks);
      }
    }
  } finally {
    await cdp.send('IO.close', { handle }).catch(() => {});
  }
}

// writePDF writes pdf to path, mode 0600, replacing a file there and
// leaving none when it fails.
export function writePDF(path, pdf) {
  mkdirSync(path.slice(0, path.lastIndexOf('/')), { recursive: true });
  const tmp = `${path}.tmp-${process.pid}`;
  try {
    writeFileSync(tmp, pdf, { mode: 0o600 });
    renameSync(tmp, path);
  } catch (err) {
    rmSync(tmp, { force: true });
    throw new Error(`the PDF was not written: ${err.message}`);
  }
}

// printPDF prints the session's active tab to args.path.
export async function printPDF(port, args, dialogs) {
  const deadline = Date.now() + (args.timeout || 30) * 1000;
  const { state, pages } = await syncTabs(port);
  const target = pages.find((p) => p.id === state.active);
  if (!target) {
    throw new Error('the session has no open tab to print');
  }
  if (dialogs && (await dialogs.open(target.id).catch(() => null))) {
    throw new Error("the tab has a JavaScript dialog open; answer it with a page action's dialog first");
  }
  const ws = await connect(target);
  const cdp = cdpSession(ws);
  try {
    const pdf = await captureCovered([cardMask(cdp)], async () => {
      const { stream } = await cdp.send('Page.printToPDF', args.params);
      return readPDFStream(cdp, stream);
    }, deadline - 1_000, 'print');
    if (!pdf) {
      throw new Error("the page was not printed: card details on it could not be covered; try again once the page has settled");
    }
    writePDF(args.path, pdf);
    return { path: args.path, bytes: pdf.length };
  } finally {
    ws.close();
  }
}

// pdfActMain is act pdf.
async function pdfActMain(argv) {
  let code = 0;
  let began = false;
  let args;
  let timer;
  try {
    args = pdfArgs(argv);
    if (!(await waitFor(CDP_PORT, 2))) {
      throw new Error('the session browser is not running');
    }
    if (heldControl()) {
      console.log('a person is controlling this browser in its live view; try again after they hand back');
      process.exit(ACT_HUMAN_CONTROL);
    }
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`gregale-browser act pdf: no answer within ${args.timeout} s`)), args.timeout * 1000);
    });
    recordEvent('action', { action_id: args.actionId, kind: 'pdf' });
    began = true;
    const dialogs = dialogClient();
    const since = await dialogs.last().catch(() => null);
    const out = await Promise.race([printPDF(CDP_PORT, args, since === null ? null : dialogs), late]);
    await printAnswer(out);
  } catch (err) {
    await printFailure(err);
    code = 1;
  } finally {
    clearTimeout(timer);
  }
  if (began) {
    recordEvent('action_end', { action_id: args.actionId, exit_code: code });
  }
  exitAfterFlush(code);
}

// --- Extraction (ADR-20261210083758 §2) -------------------------------------

// act extract reads the active tab, or every element a selector
// matches, as compact Markdown for the model call outboundd makes; no model
// is called here.

// EXTRACT_MAX_CHARS is api.SandboxBrowserExtractPageMaxChars,
// EXTRACT_MAX_BYTES api.SandboxBrowserExtractPageMaxBytes and
// EXTRACT_SELECTOR_MAX_CHARS api.SandboxBrowserExtractSelectorMaxChars.
export const EXTRACT_MAX_CHARS = 100_000;
export const EXTRACT_MAX_BYTES = 192 << 10;
export const EXTRACT_SELECTOR_MAX_CHARS = 500;
// EXTRACT_SELECTOR_NO_MATCH is api.CodeSandboxExtractSelectorNoMatch.
export const EXTRACT_SELECTOR_NO_MATCH = 'sandbox_extract_selector_no_match';

// extractArgs reads act extract's flags: --selector-b64, --timeout and
// --action-id.
export function extractArgs(argv) {
  if (argv[0] !== 'extract') {
    throw new Error('gregale-browser act: kind must be extract');
  }
  const out = { kind: 'extract', timeout: 30, selector: '' };
  const flags = argv.slice(1);
  for (let i = 0; i < flags.length; i++) {
    const flag = flags[i];
    const raw = flags[++i];
    switch (flag) {
      case '--selector-b64': {
        const v = Buffer.from(raw || '', 'base64').toString('utf8');
        if (v === '' || [...v].length > EXTRACT_SELECTOR_MAX_CHARS || /[\u0000-\u001f\u007f]/.test(v)) {
          throw new Error(`gregale-browser act extract: the selector is 1 to ${EXTRACT_SELECTOR_MAX_CHARS} printable characters`);
        }
        out.selector = v;
        break;
      }
      case '--timeout': {
        const v = Number(raw);
        if (!Number.isInteger(v) || v < 1) {
          throw new Error('gregale-browser act: --timeout needs a positive integer');
        }
        out.timeout = v;
        break;
      }
      case '--action-id':
        if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(raw || '')) {
          throw new Error('gregale-browser act: --action-id must be a UUID');
        }
        out.actionId = raw;
        break;
      case '--max-chars':
        break;
      default:
        throw new Error(`gregale-browser act: unknown flag ${flag}`);
    }
  }
  return out;
}

// extractScript is the page script that reads the page as Markdown. The
// selector reaches it as a JSON string literal, never as code; maxChars is
// a number act checked. It answers {url, title, text, truncated}, or
// {no_match: true} when the selector matches nothing.
export function extractScript(selector, maxChars = EXTRACT_MAX_CHARS) {
  return `(() => {
  const selector = ${JSON.stringify(String(selector || ''))}, maxChars = ${Number(maxChars)};
  let roots = [document.body || document.documentElement];
  if (selector) {
    let found = [];
    try { found = Array.from(document.querySelectorAll(selector)); } catch (e) { return { bad_selector: String(e && e.message || e) }; }
    // A match inside another match is read with it, not twice.
    found = found.filter((el) => !found.some((other) => other !== el && other.contains(el)));
    if (!found.length) return { no_match: true };
    roots = found;
  }
  const out = [];
  let size = 0, truncated = false;
  const push = (s) => {
    if (truncated || !s) return;
    if (size + s.length > maxChars) { out.push(s.slice(0, maxChars - size)); size = maxChars; truncated = true; return; }
    out.push(s); size += s.length;
  };
  const clean = (v) => String(v || '').replace(/\\u0000/g, '').replace(/\\s+/g, ' ').trim();
  const abs = (href) => { try { return new URL(href, document.baseURI).href; } catch (e) { return ''; } };
  const skip = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'SVG', 'CANVAS', 'IFRAME', 'OBJECT', 'EMBED', 'HEAD', 'META', 'LINK']);
  const block = new Set(['P', 'DIV', 'SECTION', 'ARTICLE', 'MAIN', 'HEADER', 'FOOTER', 'NAV', 'ASIDE', 'UL', 'OL', 'TABLE',
    'FORM', 'FIELDSET', 'BLOCKQUOTE', 'PRE', 'FIGURE', 'DL', 'DT', 'DD', 'ADDRESS', 'DETAILS', 'SUMMARY']);
  const hidden = (el) => {
    if (el.hidden || el.getAttribute('aria-hidden') === 'true') return true;
    if (typeof el.checkVisibility === 'function') return !el.checkVisibility({ checkOpacity: false, checkVisibilityCSS: true });
    const cs = getComputedStyle(el);
    return cs.display === 'none' || cs.visibility === 'hidden';
  };
  const labelOf = (el) => {
    if (el.id) { const l = document.querySelector('label[for="' + CSS.escape(el.id) + '"]'); if (l) return clean(l.innerText); }
    const p = el.closest('label'); if (p) return clean(p.innerText);
    return clean(el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.name || '');
  };
  const inline = (node) => {
    let s = '';
    for (const c of node.childNodes) {
      if (c.nodeType === 3) { s += c.nodeValue; continue; }
      if (c.nodeType !== 1 || skip.has(c.tagName) || hidden(c)) continue;
      if (c.tagName === 'BR') { s += '\\n'; continue; }
      if (c.tagName === 'A' && c.getAttribute('href')) {
        const t = clean(inline(c)); const h = abs(c.getAttribute('href'));
        s += t && h && !h.startsWith('javascript:') ? ' [' + t + '](' + h + ') ' : ' ' + t + ' ';
        continue;
      }
      if (c.tagName === 'IMG') { const a = clean(c.getAttribute('alt')); if (a) s += ' ![' + a + '] '; continue; }
      if (c.tagName === 'INPUT' || c.tagName === 'TEXTAREA' || c.tagName === 'SELECT') { s += ' ' + control(c) + ' '; continue; }
      s += inline(c);
    }
    return s;
  };
  const control = (el) => {
    const type = (el.getAttribute('type') || '').toLowerCase();
    if (type === 'hidden' || type === 'password') return '';
    let v = el.tagName === 'SELECT' ? Array.from(el.selectedOptions || []).map((o) => clean(o.textContent)).join(', ')
      : (type === 'checkbox' || type === 'radio') ? (el.checked ? 'checked' : 'unchecked') : String(el.value || '');
    return '[' + (labelOf(el) || type || el.tagName.toLowerCase()) + ': ' + clean(v).slice(0, 200) + ']';
  };
  const walk = (el, depth) => {
    if (truncated || depth > 200) return;
    for (const c of el.childNodes) {
      if (truncated) return;
      if (c.nodeType === 3) { const t = clean(c.nodeValue); if (t) push(t + ' '); continue; }
      if (c.nodeType !== 1 || skip.has(c.tagName) || hidden(c)) continue;
      const tag = c.tagName;
      if (/^H[1-6]$/.test(tag)) { push('\\n\\n' + '#'.repeat(Number(tag[1])) + ' ' + clean(inline(c)) + '\\n\\n'); continue; }
      if (tag === 'LI') { push('\\n- ' + clean(inline(c))); continue; }
      if (tag === 'TR') {
        const cells = Array.from(c.children).filter((x) => x.tagName === 'TD' || x.tagName === 'TH').map((x) => clean(inline(x)).replace(/\\|/g, '/'));
        if (cells.length) push('\\n| ' + cells.join(' | ') + ' |');
        continue;
      }
      if (tag === 'P' || tag === 'BLOCKQUOTE' || tag === 'PRE' || tag === 'DT' || tag === 'DD' || tag === 'SUMMARY' || tag === 'FIGCAPTION') {
        push('\\n\\n' + clean(inline(c)) + '\\n'); continue;
      }
      if (tag === 'A' || tag === 'IMG' || tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || tag === 'BUTTON' || tag === 'LABEL' ||
        tag === 'SPAN' || tag === 'STRONG' || tag === 'EM' || tag === 'B' || tag === 'I' || tag === 'CODE' || tag === 'SMALL' || tag === 'TIME') {
        const t = clean(inline({ childNodes: [c] })); if (t) push(t + ' '); continue;
      }
      if (block.has(tag)) push('\\n');
      walk(c, depth + 1);
      if (block.has(tag)) push('\\n');
    }
  };
  if (selector) {
    // Each match is read with its own element (a matched heading keeps its
    // #), the matches apart.
    roots.forEach((r, i) => { if (i) push('\\n\\n'); walk({ childNodes: [r] }, 0); });
  } else {
    walk(roots[0], 0);
  }
  // Postgres keeps no NUL in text.
  const text = out.join('').replace(/\\u0000/g, '').replace(/[ \\t]+\\n/g, '\\n').replace(/\\n{3,}/g, '\\n\\n').trim();
  return { url: String(location.href).slice(0, 8192), title: clean(document.title).slice(0, 1000), text, truncated };
})()`;
}

// fitExtractBytes cuts text to at most max UTF-8 bytes on a character
// boundary; truncated is set when it cut.
export function fitExtractBytes(page, max = EXTRACT_MAX_BYTES) {
  if (Buffer.byteLength(page.text, 'utf8') <= max) {
    return page;
  }
  let text = Buffer.from(page.text, 'utf8').subarray(0, max).toString('utf8');
  if (text.endsWith('�')) {
    text = text.slice(0, -1);
  }
  return { ...page, text, truncated: true };
}

// EXTRACT_OUTPUT_MAX is how large act extract's JSON may be: under
// api.SandboxTaskOutputMaxBytes, the action output vmmd relays.
export const EXTRACT_OUTPUT_MAX = 240 << 10;

// fitExtractOutput cuts the page text until the page's JSON, escapes and
// all, is at most max bytes.
export function fitExtractOutput(page, max = EXTRACT_OUTPUT_MAX) {
  let p = fitExtractBytes(page);
  for (let size = Buffer.byteLength(JSON.stringify(p)); size > max; size = Buffer.byteLength(JSON.stringify(p))) {
    // Escapes grow text in JSON; cut in proportion, a little under.
    const raw = Buffer.byteLength(p.text, 'utf8');
    p = fitExtractBytes(p, Math.max(0, Math.min(raw - 1, Math.floor((raw * max) / size) - 64)));
  }
  return p;
}

// readExtractPage reads the session's active tab for act extract.
async function readExtractPage(port, args, dialogs) {
  const { state, pages } = await syncTabs(port);
  const target = pages.find((p) => p.id === state.active);
  if (!target) {
    throw new Error('the session has no open tab to read');
  }
  if (dialogs && (await dialogs.open(target.id).catch(() => null))) {
    throw new Error("the tab has a JavaScript dialog open; answer it with a page action's dialog first");
  }
  const ws = await connect(target);
  const cdp = cdpSession(ws);
  try {
    const { result, exceptionDetails } = await cdp.send('Runtime.evaluate', { expression: extractScript(args.selector), returnByValue: true });
    if (exceptionDetails || !result || typeof result.value !== 'object' || result.value === null) {
      throw new Error('the page refused the extraction script');
    }
    const v = result.value;
    if (v.bad_selector !== undefined) {
      throw new Error(`the selector is not valid CSS: ${String(v.bad_selector).slice(0, 200)}`);
    }
    if (v.no_match) {
      return { no_match: true };
    }
    return fitExtractOutput({ url: String(v.url || ''), title: String(v.title || ''), text: String(v.text || ''), truncated: v.truncated === true });
  } finally {
    ws.close();
  }
}

// extractActMain is act extract. It prints the page as JSON; a selector
// that matches nothing prints {code, detail} and exits 1.
async function extractActMain(argv) {
  let code = 0;
  let began = false;
  let args;
  let timer;
  try {
    args = extractArgs(argv);
    if (!(await waitFor(CDP_PORT, 2))) {
      throw new Error('the session browser is not running');
    }
    if (heldControl()) {
      console.log('a person is controlling this browser in its live view; try again after they hand back');
      process.exit(ACT_HUMAN_CONTROL);
    }
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`gregale-browser act extract: no answer within ${args.timeout} s`)), args.timeout * 1000);
    });
    recordEvent('action', { action_id: args.actionId, kind: 'extract' });
    began = true;
    const dialogs = dialogClient();
    const since = await dialogs.last().catch(() => null);
    const out = await Promise.race([readExtractPage(CDP_PORT, args, since === null ? null : dialogs), late]);
    if (out.no_match) {
      await printAnswer({ code: EXTRACT_SELECTOR_NO_MATCH, detail: `the selector ${JSON.stringify(args.selector)} matched nothing on the page` });
      code = 1;
    } else {
      await printAnswer(out);
    }
  } catch (err) {
    await printFailure(err);
    code = 1;
  } finally {
    clearTimeout(timer);
  }
  if (began) {
    recordEvent('action_end', { action_id: args.actionId, exit_code: code });
  }
  exitAfterFlush(code);
}

async function main(argv) {
  if (argv[0] === 'act' && CAPTURE_KINDS.includes(argv[1])) {
    await captureActMain(argv.slice(1));
    return;
  }
  if (argv[0] === 'act' && STORAGE_STATE_KINDS.includes(argv[1])) {
    await storageStateActMain(argv.slice(1));
    return;
  }
  if (argv[0] === 'act' && argv[1] === 'help_status') {
    helpStatusMain(argv.slice(2));
    return;
  }
  if (argv[0] === 'act' && argv[1] === 'pdf') {
    await pdfActMain(argv.slice(1));
    return;
  }
  if (argv[0] === 'act' && argv[1] === 'request_rules') {
    await requestRulesMain(argv.slice(1));
    return;
  }
  if (argv[0] === 'act' && argv[1] === 'extract') {
    await extractActMain(argv.slice(1));
    return;
  }
  if (argv[0] === 'act') {
    await actMain(argv.slice(1));
    return;
  }
  if (argv[0] === 'fetch') {
    await fetchMain(argv.slice(1));
    return;
  }
  if (argv[0] === '--wait') {
    const seconds = Number(argv[1] || 30);
    process.exit((await waitFor(RELAY_PORT, seconds)) ? 0 : 1);
  }
  if (argv[0] === '--prewarm') {
    await prewarm();
    return;
  }
  if (argv[0] === 'profile-save') {
    await profileSave();
    return;
  }
  if (argv[0] === 'profile-save-clear') {
    rmSync(join(profileArea(), 'save'), { recursive: true, force: true });
    return;
  }
  if (argv[0] === 'profile-load') {
    await profileLoad();
    return;
  }
  if (argv[0] === 'profile-handback') {
    profileHandback();
    return;
  }
  if (argv[0] === 'record-on') {
    console.log(JSON.stringify(recordOn(recordArgs(argv.slice(1)))));
    return;
  }
  if (argv[0] === 'recording-take') {
    await recordingTake(argv.slice(1));
    return;
  }
  if (argv[0] === 'recording-ack') {
    recordingAck(argv.slice(1));
    return;
  }
  const dash = argv.indexOf('--');
  await start(dash >= 0 ? argv.slice(dash + 1) : [], liveArgs(dash >= 0 ? argv.slice(0, dash) : argv));
}

if (import.meta.url === `file://${process.argv[1]}` || process.argv[1]?.endsWith('/gregale-browser')) {
  main(process.argv.slice(2)).catch((err) => {
    console.error(err.message);
    process.exit(1);
  });
}
