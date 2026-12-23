// Mastra's WorkspaceFilesystem over a Gregale session's disk.
//
// Reads and writes go through the session's file API (inside /workspace;
// elsewhere through a command, up to 256 KiB a file). stat, readdir, copy,
// move, delete and mkdir run one small Python script in the guest (every
// Gregale preset has python3), so they work on any path with the same
// semantics. Relative paths resolve against /workspace.

import {
  DirectoryNotEmptyError,
  DirectoryNotFoundError,
  FileExistsError,
  FileNotFoundError,
  FilesystemError,
  IsDirectoryError,
  MastraFilesystem,
  NotDirectoryError,
  PermissionError,
  StaleFileError,
  type CopyOptions,
  type FileContent,
  type FileEntry,
  type FileStat,
  type ListOptions,
  type ProviderStatus,
  type ReadOptions,
  type RemoveOptions,
  type WriteOptions,
} from '@mastra/core/workspace';
import { CommandExitError, WORKSPACE } from '@gregale/sandbox-e2b';
import { randomBytes } from 'node:crypto';
import { posix } from 'node:path';
import type { GregaleSandbox } from './sandbox.js';
import { shellQuote } from './quote.js';

/** The guest side of every metadata operation: one JSON argument in, one JSON line out. */
export const HELPER = String.raw`
import errno, json, os, shutil, stat as S, sys
a = json.loads(sys.argv[1])
op, p = a["op"], a.get("path")

def entry(full, name):
    st = os.lstat(full)
    link = S.S_ISLNK(st.st_mode)
    try:
        t = os.stat(full) if link else st
    except OSError:
        t = st
    e = {"name": name, "dir": S.S_ISDIR(t.st_mode)}
    if link:
        e["link"] = os.readlink(full)
    elif not e["dir"]:
        e["size"] = st.st_size
    return e

def walk(root, prefix, depth, exts, out):
    for name in sorted(os.listdir(root)):
        if len(out) >= a["limit"]:
            fail("E2BIG", p)
        full = os.path.join(root, name)
        e = entry(full, prefix + name)
        if not e["dir"] and exts and os.path.splitext(name)[1].lstrip(".") not in exts:
            continue
        out.append(e)
        if e["dir"] and depth > 0 and "link" not in e:
            walk(full, prefix + name + "/", depth - 1, exts, out)

def remove(path):
    if os.path.isdir(path) and not os.path.islink(path):
        shutil.rmtree(path)
    else:
        os.unlink(path)

def fail(code, path):
    raise OSError(getattr(errno, code), os.strerror(getattr(errno, code)), path)

try:
    if op == "stat":
        st = os.stat(p)
        res = {"dir": S.S_ISDIR(st.st_mode), "size": st.st_size, "mtime": st.st_mtime_ns // 1000000,
               "btime": int(getattr(st, "st_birthtime", st.st_ctime) * 1000)}
    elif op == "readdir":
        if not os.path.isdir(p):
            fail("ENOTDIR" if os.path.exists(p) else "ENOENT", p)
        res = []
        walk(p, "", a["depth"] if a.get("recursive") else 0, [x.lstrip(".") for x in a.get("exts") or []], res)
    elif op == "rm":
        if not os.path.lexists(p):
            if not a.get("force"):
                fail("ENOENT", p)
        elif a["kind"] == "file":
            if os.path.isdir(p) and not os.path.islink(p):
                fail("EISDIR", p)
            os.unlink(p)
        elif not os.path.isdir(p):
            fail("ENOTDIR", p)
        elif a.get("recursive"):
            shutil.rmtree(p)
        else:
            os.rmdir(p)
        res = True
    elif op == "mkdir":
        if a.get("recursive"):
            os.makedirs(p, exist_ok=True)
        elif not os.path.isdir(p):
            os.mkdir(p)
        res = True
    elif op in ("cp", "mv"):
        src, dst = p, a["dest"]
        if not os.path.lexists(src):
            fail("ENOENT", src)
        src_dir = os.path.isdir(src) and not os.path.islink(src)
        if op == "cp" and src_dir and not a.get("recursive"):
            fail("EISDIR", src)
        # Every check before anything at dst is removed.
        if src_dir and os.path.realpath(dst).startswith(os.path.realpath(src) + os.sep):
            fail("EINVAL", dst)
        if os.path.lexists(dst):
            if os.path.exists(dst) and os.path.samefile(src, dst):
                if op == "cp":
                    fail("EINVAL", dst)
                print(json.dumps({"ok": True}))
                sys.exit(0)
            if not a.get("overwrite"):
                fail("EEXIST", dst)
            dst_dir = os.path.isdir(dst) and not os.path.islink(dst)
            if dst_dir and not src_dir:
                fail("EISDIR", dst)
            if src_dir and not dst_dir:
                fail("ENOTDIR", dst)
            remove(dst)
        parent = os.path.dirname(dst)
        if parent:
            os.makedirs(parent, exist_ok=True)
        if op == "mv":
            shutil.move(src, dst)
        elif src_dir:
            shutil.copytree(src, dst, symlinks=True)
        else:
            shutil.copy2(src, dst, follow_symlinks=False)
        res = True
    elif op == "append":
        # The new bytes arrive in a temporary file (written through the file
        # API, so any size) and are added in O_APPEND mode, so concurrent
        # appends never overwrite each other.
        tmp = a["from"]
        try:
            parent = os.path.dirname(p)
            if parent:
                os.makedirs(parent, exist_ok=True)
            with open(tmp, "rb") as f, open(p, "ab") as out:
                shutil.copyfileobj(f, out, 1 << 20)
        finally:
            os.unlink(tmp)
        res = True
    else:
        raise ValueError("unknown op " + op)
    print(json.dumps({"ok": res}))
except OSError as e:
    print(json.dumps({"err": errno.errorcode.get(e.errno, "EIO"), "path": e.filename or p, "msg": e.strerror or str(e)}))
`;

/** The most entries one readdir answers; a larger tree is refused with E2BIG. */
export const READDIR_MAX_ENTRIES = 10_000;

/**
 * How long a copy, move, delete or listing may run in the guest, in ms:
 * the Hobby plan's command cap, so it holds on every plan with sandboxes.
 */
export const HEAVY_OP_TIMEOUT_MS = 300_000;

const HEAVY_OPS = new Set(['cp', 'mv', 'rm', 'readdir', 'append']);

type HelperEntry = { name: string; dir: boolean; size?: number; link?: string };
type HelperStat = { dir: boolean; size: number; mtime: number; btime: number };

function bytesOf(content: FileContent): string | Uint8Array {
  return typeof content === 'string' ? content : new Uint8Array(content.buffer, content.byteOffset, content.byteLength);
}

/** The guest's errno as Mastra's filesystem error. */
export function fsError(code: string, path: string, message: string): Error {
  switch (code) {
    case 'ENOENT':
      return new FileNotFoundError(path);
    case 'EEXIST':
      return new FileExistsError(path);
    case 'EISDIR':
      return new IsDirectoryError(path);
    case 'ENOTDIR':
      return new NotDirectoryError(path);
    case 'ENOTEMPTY':
      return new DirectoryNotEmptyError(path);
    case 'EACCES':
    case 'EPERM':
      return new PermissionError(path, 'access');
    case 'E2BIG':
      return new FilesystemError(`${path}: more than ${READDIR_MAX_ENTRIES} entries; list a narrower path or set maxDepth`, code, path);
    default:
      return new FilesystemError(`${path}: ${message}`, code, path);
  }
}

/** A Gregale session's disk as a Mastra workspace filesystem. */
export class GregaleSandboxFilesystem extends MastraFilesystem {
  readonly id: string;
  readonly name = 'GregaleSandboxFilesystem';
  readonly provider = 'gregale';
  readonly basePath = WORKSPACE;
  status: ProviderStatus = 'pending';
  readonly #sandbox: GregaleSandbox;

  constructor(sandbox: GregaleSandbox) {
    super({ name: 'GregaleSandboxFilesystem' });
    this.#sandbox = sandbox;
    this.id = `${sandbox.id}-fs`;
  }

  /** Starts the sandbox if it is not running; the sandbox owns the session. */
  override async init(): Promise<void> {
    await this.#sandbox.ensureRunning();
  }

  /** Nothing to release: destroying the sandbox ends the session. */
  override async destroy(): Promise<void> {}

  resolveAbsolutePath(path: string): string {
    return posix.resolve(WORKSPACE, path);
  }

  /**
   * Starts the sandbox if it is not running, on every call: the sandbox may
   * have been stopped or replaced since the filesystem was first used.
   */
  async #ready(): Promise<void> {
    await this.ensureReady();
    await this.#sandbox.ensureRunning();
  }

  async #helper<T>(args: Record<string, unknown> & { op: string; path: string }): Promise<T> {
    await this.#ready();
    const cmd = `python3 -c ${shellQuote(HELPER)} ${shellQuote(JSON.stringify({ limit: READDIR_MAX_ENTRIES, ...args }))}`;
    const timeoutMs = HEAVY_OPS.has(args.op) ? HEAVY_OP_TIMEOUT_MS : undefined;
    let stdout: string;
    try {
      const res = await this.#sandbox.instance.commands.run(cmd, timeoutMs ? { timeoutMs } : {});
      if (res.truncated) throw new FilesystemError(`${args.path}: the ${args.op} answer was larger than the plan's command output cap`, 'EFBIG', args.path);
      stdout = res.stdout;
    } catch (err) {
      if (!(err instanceof CommandExitError)) throw err;
      // python3 missing, a crash, or the time limit: say so in Mastra's terms.
      const why = err.error ?? (err.stderr.trim().split('\n').at(-1) || `exit ${err.exitCode}`);
      throw new FilesystemError(`${args.path}: ${args.op} failed in the sandbox: ${why}`, err.error === 'the command timed out' ? 'ETIMEDOUT' : 'EIO', args.path);
    }
    let out: { ok?: T; err?: string; path?: string; msg?: string };
    try {
      out = JSON.parse(stdout.trim().split('\n').at(-1) ?? '');
    } catch {
      throw new FilesystemError(`${args.path}: ${args.op} gave no answer the provider could read`, 'EIO', args.path);
    }
    if (out.err) throw fsError(out.err, out.path ?? args.path, out.msg ?? out.err);
    return out.ok as T;
  }

  async readFile(path: string, options: ReadOptions = {}): Promise<string | Buffer> {
    await this.#ready();
    const abs = this.resolveAbsolutePath(path);
    let bytes: Uint8Array;
    try {
      bytes = await this.#sandbox.instance.files.read(abs, { format: 'bytes' });
    } catch (err) {
      // Say why in Mastra's terms: missing, or a directory.
      const st = await this.#helper<HelperStat>({ op: 'stat', path: abs }).catch((e: unknown) => {
        throw e instanceof FileNotFoundError ? new FileNotFoundError(path) : err;
      });
      if (st.dir) throw new IsDirectoryError(path);
      throw err;
    }
    const buf = Buffer.from(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    return options.encoding ? buf.toString(options.encoding) : buf;
  }

  async writeFile(path: string, content: FileContent, options: WriteOptions = {}): Promise<void> {
    await this.#ready();
    const abs = this.resolveAbsolutePath(path);
    if (options.overwrite === false || options.expectedMtime) {
      const st = await this.#helper<HelperStat>({ op: 'stat', path: abs }).catch((err: unknown) => {
        if (err instanceof FileNotFoundError) return undefined;
        throw err;
      });
      if (st && options.overwrite === false) throw new FileExistsError(path);
      if (st && options.expectedMtime && st.mtime !== options.expectedMtime.getTime()) {
        throw new StaleFileError(path, options.expectedMtime, new Date(st.mtime));
      }
    }
    if (options.recursive === false) {
      const parent = posix.dirname(abs);
      const st = await this.#helper<HelperStat>({ op: 'stat', path: parent }).catch(() => undefined);
      if (!st?.dir) throw new DirectoryNotFoundError(posix.dirname(path));
    }
    await this.#sandbox.instance.files.write(abs, bytesOf(content));
  }

  /**
   * Appends in the guest: the bytes go to a temporary file in /workspace
   * through the file API, then the helper adds them in O_APPEND mode and
   * removes it. Any size, any path, and concurrent appends both land.
   */
  async appendFile(path: string, content: FileContent): Promise<void> {
    await this.#ready();
    const tmp = `${WORKSPACE}/.gregale-append-${randomBytes(8).toString('hex')}`;
    await this.#sandbox.instance.files.write(tmp, bytesOf(content));
    try {
      await this.#helper({ op: 'append', path: this.resolveAbsolutePath(path), from: tmp });
    } catch (err) {
      // The helper removes it itself; this covers a helper that never ran.
      await this.#sandbox.instance.files.remove(tmp).catch(() => undefined);
      throw err;
    }
  }

  async deleteFile(path: string, options: RemoveOptions = {}): Promise<void> {
    await this.#helper({ op: 'rm', kind: 'file', path: this.resolveAbsolutePath(path), force: options.force });
  }

  async copyFile(src: string, dest: string, options: CopyOptions = {}): Promise<void> {
    await this.#helper({ op: 'cp', path: this.resolveAbsolutePath(src), dest: this.resolveAbsolutePath(dest), overwrite: options.overwrite ?? true, recursive: options.recursive });
  }

  async moveFile(src: string, dest: string, options: CopyOptions = {}): Promise<void> {
    await this.#helper({ op: 'mv', path: this.resolveAbsolutePath(src), dest: this.resolveAbsolutePath(dest), overwrite: options.overwrite ?? true });
  }

  async mkdir(path: string, options: { recursive?: boolean } = {}): Promise<void> {
    await this.#helper({ op: 'mkdir', path: this.resolveAbsolutePath(path), recursive: options.recursive ?? true });
  }

  async rmdir(path: string, options: RemoveOptions = {}): Promise<void> {
    await this.#helper({ op: 'rm', kind: 'dir', path: this.resolveAbsolutePath(path), recursive: options.recursive, force: options.force });
  }

  async readdir(path: string, options: ListOptions = {}): Promise<FileEntry[]> {
    const exts = options.extension === undefined ? [] : Array.isArray(options.extension) ? options.extension : [options.extension];
    const entries = await this.#helper<HelperEntry[]>({
      op: 'readdir',
      path: this.resolveAbsolutePath(path),
      recursive: options.recursive,
      depth: options.maxDepth ?? 100,
      exts,
    });
    return entries.map((e) => ({
      name: e.name,
      type: e.dir ? 'directory' : 'file',
      ...(e.size !== undefined ? { size: e.size } : {}),
      ...(e.link !== undefined ? { isSymlink: true, symlinkTarget: e.link } : {}),
    }));
  }

  async exists(path: string): Promise<boolean> {
    await this.#ready();
    return await this.#sandbox.instance.files.exists(this.resolveAbsolutePath(path));
  }

  async stat(path: string): Promise<FileStat> {
    const abs = this.resolveAbsolutePath(path);
    const st = await this.#helper<HelperStat>({ op: 'stat', path: abs });
    return {
      name: posix.basename(abs),
      path: abs,
      type: st.dir ? 'directory' : 'file',
      size: st.size,
      createdAt: new Date(st.btime),
      modifiedAt: new Date(st.mtime),
    };
  }
}
