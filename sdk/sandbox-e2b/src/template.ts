// Template: a sandbox image written in code (ADR-20261225170000 §2). The
// builder makes a Dockerfile and an archive of the copied files; Gregale
// builds them in a builder microVM, like `gregale sandbox template publish`.
// Written from E2B's public documentation.

import { createHash } from 'node:crypto';
import { lstat, readdir, readFile } from 'node:fs/promises';
import { isAbsolute, join, normalize, posix, sep } from 'node:path';
import { promisify } from 'node:util';
import { gzip } from 'node:zlib';

import { ApiError, Api, toSandboxError } from './api.js';
import { InvalidArgumentError, NotFoundError, SandboxError, TimeoutError } from './errors.js';
import type { ConnectionOpts } from './sandbox.js';
import { controlCall } from './volume.js';

/** The most a template's copied files may add up to, before compression. */
export const TEMPLATE_CONTEXT_MAX_BYTES = 100 * 1024 * 1024;
const BUILD_TIMEOUT_MS = 20 * 60 * 1000;
const POLL_MS = 3000;
/** Polls in a row that may fail before a build is given up on: about a minute. */
const POLL_FAILURES_MAX = 20;
/** Directory entries copy() leaves out unless they are named themselves. */
const SKIPPED = new Set(['.git', 'node_modules', '.venv', '__pycache__']);
const DONE = new Set(['live', 'failed', 'cancelled', 'superseded', 'built']);

type Step = { user?: string; line: string };
type ContextFile = { path: string; mode: number; data: Uint8Array };

/** GET /v1/sandbox-templates/{name}. */
export type TemplateInfo = {
  name: string;
  app: string;
  ready: boolean;
  start_cmd?: string;
  ready_cmd?: string;
  ready_timeout_s: number;
  build?: { id: string; status: string; error?: string };
  /** Names of builds, each started as 'name:tag'. */
  tags?: TemplateTag[];
  built_at?: string;
  created_at: string;
  updated_at: string;
};

export type TemplateTag = { tag: string; build_id: string; updated_at: string };

/** One of GET /v1/sandbox-templates/{name}/builds. */
export type TemplateVersion = {
  id: string;
  status: string;
  error?: string;
  created_at: string;
  /** Sessions can start from it; old builds without a tag are deleted. */
  available: boolean;
  tags: string[];
  start_cmd?: string;
  ready_cmd?: string;
};

export type TemplateOpts = {
  /** The directory copy() reads from; the working directory by default. */
  fileContextPath?: string;
};

export type TemplateBuildOpts = ConnectionOpts & {
  /** How long to wait for the build; 20 minutes by default. */
  buildTimeoutMs?: number;
  /** For tests: how often to ask for the build's state. */
  pollMs?: number;
};

/** A template's Dockerfile, copied files and the name its content gives it. */
export type RenderedTemplate = { dockerfile: string; files: ContextFile[]; name: string };

function quote(word: string): string {
  return /^[A-Za-z0-9_@%+=:,./-]+$/.test(word) ? word : `'${word.replaceAll("'", `'\\''`)}'`;
}

function words(value: string | string[]): string[] {
  return Array.isArray(value) ? value : [value];
}

function line(value: string, what: string): string {
  if (!value || /[\r\n\0]/.test(value)) throw new InvalidArgumentError(`${what} must be one line`);
  return value;
}

/**
 * A sandbox image in code. Each method adds a step and answers the template.
 *
 * ```ts
 * const image = Template().fromPythonImage('3.13').aptInstall('ffmpeg').pipInstall(['pandas']);
 * const sbx = await Sandbox.create(image); // built once, then reused
 * ```
 */
export class TemplateBuilder {
  readonly #context: string;
  #base = 'debian:13-slim';
  #steps: Step[] = [];
  #user: string | undefined;
  #copies: string[] = [];
  #startCmd = '';
  #readyCmd = '';
  #readyTimeoutS = 60;

  constructor(opts: TemplateOpts = {}) {
    this.#context = opts.fileContextPath ?? process.cwd();
  }

  /** Starts from an OCI image. It needs a shell (/bin/sh). */
  fromImage(image: string): this {
    this.#base = line(image, 'the base image');
    if (/\s/.test(image)) throw new InvalidArgumentError('the base image must be one reference');
    return this;
  }

  /** Starts from Docker's slim Python image. */
  fromPythonImage(version = '3.13'): this {
    return this.fromImage(`python:${version}-slim`);
  }

  /** Starts from Docker's slim Node image. */
  fromNodeImage(version = '24'): this {
    return this.fromImage(`node:${version}-slim`);
  }

  fromDebianImage(variant = '13-slim'): this {
    return this.fromImage(`debian:${variant}`);
  }

  fromUbuntuImage(version = '24.04'): this {
    return this.fromImage(`ubuntu:${version}`);
  }

  /** Runs a shell command, or several joined with &&. */
  runCmd(command: string | string[], opts: { user?: string } = {}): this {
    const list = words(command);
    if (!list.length || list.some((c) => !c.trim() || c.includes('\0'))) throw new InvalidArgumentError('runCmd needs a command');
    // The exec form keeps newlines and Dockerfile escapes out of the command.
    return this.#step(`RUN ${JSON.stringify(['/bin/sh', '-c', list.join(' && ')])}`, opts.user);
  }

  /**
   * Installs Debian or Ubuntu packages, as root. On a base image with its own
   * non-root user, name that user with setUser: a Dockerfile cannot ask for
   * the base's user back.
   */
  aptInstall(packages: string | string[]): this {
    const list = words(packages).map(quote).join(' ');
    return this.runCmd(
      `apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ${list} && rm -rf /var/lib/apt/lists/*`,
      { user: 'root' },
    );
  }

  /** Installs Python packages with pip. */
  pipInstall(packages: string | string[]): this {
    return this.runCmd(`pip install --no-cache-dir ${words(packages).map(quote).join(' ')}`);
  }

  /** Installs npm packages in the working directory, or globally with g. */
  npmInstall(packages: string | string[], opts: { g?: boolean; dev?: boolean } = {}): this {
    const flags = `${opts.g ? ' -g' : ''}${opts.dev ? ' --save-dev' : ''}`;
    return this.runCmd(`npm install${flags} ${words(packages).map(quote).join(' ')}`);
  }

  /**
   * Sets environment variables for later steps and the sessions. Values are
   * literal, except that a variable can extend itself: { PATH: '/opt/bin:$PATH' }.
   */
  setEnvs(envs: Record<string, string>): this {
    for (const [key, value] of Object.entries(envs)) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key)) throw new InvalidArgumentError(`${JSON.stringify(key)} is not a variable name`);
      if (/[\r\n\0]/.test(value)) throw new InvalidArgumentError(`${key} must be one line`);
      const literal = new RegExp(`[\\\\"]|\\$(?!${key}(?![A-Za-z0-9_])|\\{${key}\\})`, 'g');
      this.#step(`ENV ${key}="${value.replace(literal, '\\$&')}"`);
    }
    return this;
  }

  /** The directory later steps run in. */
  setWorkdir(dir: string): this {
    return this.#step(`WORKDIR ${line(dir, 'the working directory')}`);
  }

  /** The user later steps run as. */
  setUser(user: string): this {
    this.#user = line(user, 'the user');
    return this;
  }

  /**
   * Copies a file, or a directory's contents, from the context directory.
   * Inside a directory, .git, node_modules, .venv, __pycache__ and .env files
   * are left out; name one itself to copy it.
   */
  copy(src: string, dest: string): this {
    const rel = normalize(src).split(sep).join('/').replace(/\/+$/, '') || '.';
    if (isAbsolute(src) || rel === '..' || rel.startsWith('../')) throw new InvalidArgumentError(`copy: ${src} must be inside the context directory`);
    if (/[*?[\]]/.test(rel)) throw new InvalidArgumentError(`copy: ${src}: patterns are not supported; name a file or a directory`);
    this.#copies.push(rel);
    return this.#step(`COPY ${JSON.stringify([posix.join('context', rel), line(dest, 'the destination')])}`);
  }

  /**
   * Runs start in the background each time a session boots; the session is
   * ready once ready, polled each second, exits 0.
   */
  setStartCmd(start: string, ready = '', opts: { readyTimeoutS?: number } = {}): this {
    this.#startCmd = start;
    this.#readyCmd = ready;
    this.#readyTimeoutS = opts.readyTimeoutS ?? 60;
    return this;
  }

  /** The commands PUT /v1/sandbox-templates/{name} takes. */
  get commands(): { start_cmd: string; ready_cmd: string; ready_timeout_s: number } {
    return { start_cmd: this.#startCmd, ready_cmd: this.#readyCmd, ready_timeout_s: this.#readyTimeoutS };
  }

  /** The Dockerfile the steps make. */
  toDockerfile(): string {
    const out = [`FROM ${this.#base}`];
    // A step without a user keeps the current one: the image's until a step
    // or setUser names another.
    let user: string | undefined;
    const become = (next?: string) => {
      if (next !== undefined && next !== user) out.push(`USER ${(user = next)}`);
    };
    for (const step of this.#steps) {
      become(step.user);
      out.push(step.line);
    }
    become(this.#user);
    return `${out.join('\n')}\n`;
  }

  /** Reads the copied files and names the template by its whole content. */
  async render(): Promise<RenderedTemplate> {
    const files = new Map<string, ContextFile>();
    let total = 0;
    // Answers whether rel is, or holds, a file that goes into the archive.
    const add = async (rel: string, named: boolean): Promise<boolean> => {
      const full = join(this.#context, rel);
      const info = await lstat(full).catch(() => undefined);
      if (!info) throw new InvalidArgumentError(`copy: ${rel} does not exist in ${this.#context}`);
      if (info.isDirectory()) {
        let found = false;
        for (const name of await readdir(full)) {
          if (!SKIPPED.has(name) && name !== '.env' && !name.startsWith('.env.')) found = (await add(posix.join(rel, name), false)) || found;
        }
        // The archive holds files only, so COPY would not find this directory.
        if (named && !found) throw new InvalidArgumentError(`copy: ${rel} has no files to copy; .git, node_modules, .venv, __pycache__, .env files and links inside a directory are left out`);
        return found;
      }
      if (!info.isFile()) {
        if (!named) return false; // Links and sockets inside a copied directory.
        throw new InvalidArgumentError(`copy: ${rel} is not a regular file or directory`);
      }
      const path = posix.join('context', rel);
      if (files.has(path)) return true;
      total += info.size;
      if (total > TEMPLATE_CONTEXT_MAX_BYTES) throw new InvalidArgumentError(`copy: the files are over ${TEMPLATE_CONTEXT_MAX_BYTES} bytes (TEMPLATE_CONTEXT_MAX_BYTES)`);
      files.set(path, { path, mode: info.mode & 0o111 ? 0o755 : 0o644, data: await readFile(full) });
      return true;
    };
    for (const rel of this.#copies) await add(rel, true);
    const dockerfile = this.toDockerfile();
    const sorted = [...files.values()].sort((a, b) => Buffer.compare(Buffer.from(a.path), Buffer.from(b.path)));
    const hash = createHash('sha256');
    const field = (value: string | Uint8Array) => {
      const bytes = typeof value === 'string' ? Buffer.from(value) : value;
      hash.update(`${bytes.length}:`).update(bytes);
    };
    for (const value of ['template-v1', dockerfile, this.#startCmd, this.#readyCmd, String(this.#readyTimeoutS)]) field(value);
    for (const f of sorted) {
      field(f.path);
      field(f.mode.toString(8));
      field(f.data);
    }
    return { dockerfile, files: sorted, name: `img-${hash.digest('hex').slice(0, 24)}` };
  }

  #step(text: string, user = this.#user): this {
    this.#steps.push({ line: text, user });
    return this;
  }
}

/** One ustar header and its padded data. */
function tarEntry(path: string, mode: number, data: Uint8Array): Uint8Array[] {
  let name = Buffer.from(path);
  let prefix = Buffer.alloc(0);
  if (name.length > 100) {
    // ustar splits a long path at a slash: 155 bytes of prefix, 100 of name.
    let cut = -1;
    for (let i = name.indexOf(47); i !== -1 && i <= 155; i = name.indexOf(47, i + 1)) if (name.length - i - 1 <= 100) cut = cut === -1 ? i : cut;
    if (cut < 1) throw new InvalidArgumentError(`copy: the path ${path} is too long`);
    prefix = name.subarray(0, cut);
    name = name.subarray(cut + 1);
  }
  const head = Buffer.alloc(512);
  name.copy(head, 0);
  head.write(`${mode.toString(8).padStart(7, '0')}\0`, 100);
  head.write('0000000\0', 108);
  head.write('0000000\0', 116);
  head.write(`${data.length.toString(8).padStart(11, '0')}\0`, 124);
  head.write('00000000000\0', 136);
  head.write('        ', 148);
  head.write('0', 156);
  head.write('ustar\x0000', 257);
  prefix.copy(head, 345);
  head.write(`${head.reduce((sum, byte) => sum + byte, 0).toString(8).padStart(6, '0')}\0 `, 148);
  return [head, data, Buffer.alloc((512 - (data.length % 512)) % 512)];
}

async function archive(rendered: RenderedTemplate): Promise<Uint8Array> {
  const parts = tarEntry('Dockerfile', 0o644, Buffer.from(rendered.dockerfile));
  for (const f of rendered.files) parts.push(...tarEntry(f.path, f.mode, f.data));
  parts.push(Buffer.alloc(1024));
  return await promisify(gzip)(Buffer.concat(parts));
}

function multipart(boundary: string, source: Uint8Array): Uint8Array {
  const head = `--${boundary}\r\nContent-Disposition: form-data; name="dockerfile"\r\n\r\ntrue\r\n--${boundary}\r\nContent-Disposition: form-data; name="source"; filename="template.tar.gz"\r\nContent-Type: application/gzip\r\n\r\n`;
  return Buffer.concat([Buffer.from(head), source, Buffer.from(`\r\n--${boundary}--\r\n`)]);
}

const path = (name: string) => `/v1/sandbox-templates/${encodeURIComponent(name)}`;
const tagPath = (name: string, tag: string) => `${path(name)}/tags/${encodeURIComponent(tag)}`;

/** The tag a plain name starts; without it that is the newest build. */
const DEFAULT_TAG = 'default';
const TAG = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;
const BUILD_ID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/;

function splitRef(ref: string): [string, string] {
  const at = ref.indexOf(':');
  return at < 0 ? [ref, ''] : [ref.slice(0, at), ref.slice(at + 1)];
}

function tagList(tags: string | string[] | undefined): string[] {
  const list = typeof tags === 'string' ? [tags] : (tags ?? []);
  for (const tag of list) {
    if (!TAG.test(tag) || BUILD_ID.test(tag.toLowerCase())) throw new InvalidArgumentError(`"${tag}" is not a tag: use 1-128 letters, digits, dots, underscores and hyphens`);
  }
  return list;
}

const taggedBuild = (info: TemplateInfo, tag: string) => info.tags?.find((t) => t.tag === tag)?.build_id;

async function setTag(name: string, tag: string, buildId: string | undefined, opts: ConnectionOpts): Promise<TemplateTag> {
  return await controlCall<TemplateTag>(opts, `template ${name}:${tag}`, 'PUT', tagPath(name, tag), { build_id: buildId });
}

async function deleteTag(name: string, tag: string, opts: ConnectionOpts): Promise<void> {
  try {
    await new Api(opts).control<void>('DELETE', tagPath(name, tag), { signal: opts.signal, timeoutMs: opts.requestTimeoutMs });
  } catch (err) {
    if (!(err instanceof ApiError) || err.code !== 'sandbox_template_version_not_found') throw toSandboxError(err, `template ${name}:${tag}`);
  }
}

async function find(name: string, opts: ConnectionOpts): Promise<TemplateInfo | undefined> {
  try {
    return await new Api(opts).control<TemplateInfo>('GET', path(name), { signal: opts.signal, timeoutMs: opts.requestTimeoutMs });
  } catch (err) {
    if (err instanceof ApiError && err.code === 'sandbox_template_not_found') return undefined;
    throw toSandboxError(err, `template ${name}`);
  }
}

/** Whether asking again may work: no answer, a busy API or one restarting. */
function transient(err: unknown): boolean {
  const cause = err instanceof SandboxError && err.cause instanceof ApiError ? err.cause : err;
  if (cause instanceof ApiError) return cause.status >= 500 || cause.status === 429 || cause.status === 408;
  // fetch reports a connection that failed or broke off as a TypeError.
  return cause instanceof TimeoutError || cause instanceof TypeError || cause instanceof SyntaxError;
}

/**
 * Polls until build id is live. Without an id any build of the name will do,
 * because a name made from the content always means the same image. The build
 * goes on without this client, so a poll that fails is tried again.
 */
async function wait(name: string, id: string, opts: TemplateBuildOpts): Promise<TemplateInfo> {
  const limit = opts.buildTimeoutMs ?? BUILD_TIMEOUT_MS;
  const until = Date.now() + limit;
  const pause = () => new Promise((done) => setTimeout(done, opts.pollMs ?? POLL_MS));
  for (let failures = 0; ; ) {
    let info: TemplateInfo | undefined;
    try {
      info = await find(name, opts);
      failures = 0;
    } catch (err) {
      if (opts.signal?.aborted || !transient(err) || ++failures >= POLL_FAILURES_MAX || Date.now() >= until) throw err;
      await pause();
      continue;
    }
    if (!info) throw new SandboxError(`template ${name} was deleted while it was building`);
    if (!id && info.ready) return info;
    // The API shows only the newest build, so another id means ours lost.
    if (id && info.build && info.build.id !== id) throw new SandboxError(`template ${name}: build ${id} was replaced by a newer one, ${info.build.id}`);
    if (info.build && DONE.has(info.build.status)) {
      if (info.build.status === 'live') return info;
      throw new SandboxError(`template ${name}: build ${info.build.id} ${info.build.status}: ${info.build.error || 'no error recorded'}`);
    }
    if (Date.now() >= until) throw new TimeoutError(`template ${name} is still building after ${limit} ms`);
    opts.signal?.throwIfAborted();
    await pause();
  }
}

async function publish(name: string, template: TemplateBuilder, rendered: RenderedTemplate, opts: TemplateBuildOpts, anyBuild = false): Promise<TemplateInfo> {
  const source = await archive(rendered);
  const info = await controlCall<TemplateInfo>(opts, `template ${name}`, 'PUT', path(name), template.commands);
  const boundary = `gregale-${createHash('sha256').update(source).digest('hex')}`;
  let build: { id: string };
  try {
    build = await new Api(opts).control<{ id: string }>('POST', `/v1/apps/${encodeURIComponent(info.app)}/deployments`, {
      body: multipart(boundary, source),
      contentType: `multipart/form-data; boundary=${boundary}`,
      signal: opts.signal,
      timeoutMs: opts.requestTimeoutMs,
    });
  } catch (err) {
    throw toSandboxError(err, `template ${name}`);
  }
  return await wait(name, anyBuild ? '' : build.id, opts);
}

/**
 * The name of the account's template with exactly this content, building it
 * if there is none yet. Sandbox.create(template) calls it.
 */
export async function ensureTemplate(template: TemplateBuilder, opts: TemplateBuildOpts = {}): Promise<string> {
  const rendered = await template.render();
  const info = await find(rendered.name, opts);
  if (info?.ready) return rendered.name;
  if (info?.build && !DONE.has(info.build.status)) await wait(rendered.name, '', opts);
  else await publishContent(template, rendered, opts);
  return rendered.name;
}

/**
 * Publishes an image under its content's name. At the plan's template limit it
 * deletes the images that never built, which no session can use, and tries
 * once more. Images that work are the caller's to delete.
 */
async function publishContent(template: TemplateBuilder, rendered: RenderedTemplate, opts: TemplateBuildOpts): Promise<void> {
  try {
    await publish(rendered.name, template, rendered, opts, true);
  } catch (err) {
    if (!(err instanceof SandboxError) || !(err.cause instanceof ApiError) || err.cause.code !== 'agent_limit' || !(await deleteFailedImages(opts))) throw err;
    await publish(rendered.name, template, rendered, opts, true);
  }
}

async function deleteFailedImages(opts: ConnectionOpts): Promise<boolean> {
  let deleted = false;
  for (const t of await Template.list(opts)) {
    if (!/^img-[0-9a-f]{24}$/.test(t.name) || t.ready || t.build?.status !== 'failed') continue;
    deleted = (await Template.delete(t.name, opts)) || deleted;
  }
  return deleted;
}

type TemplateFactory = {
  (opts?: TemplateOpts): TemplateBuilder;
  /**
   * Builds the template under a name of your own and waits for it. A tag, in
   * the name ('web:v2') or in `tags`, names this build: start it with
   * Sandbox.create('web:v2'). A build with tags alone leaves what the plain
   * name starts; one without starts from the plain name.
   */
  build(template: TemplateBuilder, name: string, opts?: TemplateBuildOpts & { tags?: string[] }): Promise<TemplateInfo>;
  /**
   * Has tags name the build `targetName` does: 'web:v2' a tag's,
   * 'web:<build id>' any build's, 'web' the one it starts now. Assign
   * 'default' to choose what the plain name starts, such as to go back.
   */
  assignTags(targetName: string, tags: string | string[], opts?: ConnectionOpts): Promise<{ buildId: string; tags: string[] }>;
  /** Removes tags; a build no tag names is kept while it is one of the newest. */
  removeTags(name: string, tags: string | string[], opts?: ConnectionOpts): Promise<void>;
  getTags(name: string, opts?: ConnectionOpts): Promise<{ tag: string; buildId: string; updatedAt: Date }[]>;
  /** Gregale only: the template's builds, newest first, with their tags and whether sessions can still start from each. */
  listBuilds(name: string, opts?: ConnectionOpts): Promise<TemplateVersion[]>;
  /** The account's templates, built from code or not. */
  list(opts?: ConnectionOpts): Promise<TemplateInfo[]>;
  exists(name: string, opts?: ConnectionOpts): Promise<boolean>;
  /** Deletes a template; false when there is none. Running sessions stay. */
  delete(name: string, opts?: ConnectionOpts): Promise<boolean>;
};

/** Starts a sandbox image in code; see TemplateBuilder. */
export const Template: TemplateFactory = Object.assign((opts?: TemplateOpts) => new TemplateBuilder(opts), {
  async build(template: TemplateBuilder, ref: string, opts: TemplateBuildOpts & { tags?: string[] } = {}) {
    const [name, version] = splitRef(ref);
    const tags = tagList([...(version ? [version] : []), ...(opts.tags ?? [])]);
    const before = tags.length > 0 ? await find(name, opts) : undefined;
    if (before?.ready && !tags.includes(DEFAULT_TAG) && !taggedBuild(before, DEFAULT_TAG)) {
      // The plain name keeps what it starts while this build goes live.
      await setTag(name, DEFAULT_TAG, undefined, opts);
    }
    const built = await publish(name, template, await template.render(), opts);
    for (const tag of tags) await setTag(name, tag, built.build?.id, opts);
    if (tags.length === 0) {
      if (!taggedBuild(built, DEFAULT_TAG)) return built;
      await deleteTag(name, DEFAULT_TAG, opts);
    }
    return (await find(name, opts)) ?? built;
  },
  async assignTags(targetName: string, tags: string | string[], opts: ConnectionOpts = {}) {
    const [name, version] = splitRef(targetName);
    const list = tagList(tags);
    let buildId: string | undefined = version;
    if (!BUILD_ID.test(version)) {
      const info = await controlCall<TemplateInfo>(opts, `template ${name}`, 'GET', path(name));
      buildId = taggedBuild(info, version || DEFAULT_TAG);
      if (!buildId && version && version !== DEFAULT_TAG) throw new NotFoundError(`template ${name} has no tag ${version}`);
    }
    for (const tag of list) buildId = (await setTag(name, tag, buildId, opts)).build_id;
    return { buildId: buildId ?? '', tags: list };
  },
  async removeTags(name: string, tags: string | string[], opts: ConnectionOpts = {}) {
    for (const tag of tagList(tags)) await deleteTag(name, tag, opts);
  },
  async getTags(name: string, opts: ConnectionOpts = {}) {
    const info = await controlCall<TemplateInfo>(opts, `template ${name}`, 'GET', path(name));
    return (info.tags ?? []).map((t) => ({ tag: t.tag, buildId: t.build_id, updatedAt: new Date(t.updated_at) }));
  },
  async listBuilds(name: string, opts: ConnectionOpts = {}) {
    return (await controlCall<{ items: TemplateVersion[] }>(opts, `template ${name}`, 'GET', `${path(name)}/builds`)).items;
  },
  async list(opts: ConnectionOpts = {}) {
    return (await controlCall<{ items: TemplateInfo[] }>(opts, 'templates', 'GET', '/v1/sandbox-templates')).items;
  },
  async exists(name: string, opts: ConnectionOpts = {}) {
    return (await find(name, opts)) !== undefined;
  },
  async delete(name: string, opts: ConnectionOpts = {}) {
    if (!(await find(name, opts))) return false;
    await controlCall<void>(opts, `template ${name}`, 'DELETE', path(name));
    return true;
  },
});
