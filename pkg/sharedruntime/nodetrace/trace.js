'use strict'
// Gregale dependency trace (ADR-20261130205742). The builder writes the
// bundled form of this file into a Node app's build and runs it after the
// app's build, from /app, with the app's own Node:
//
//   node /tmp/gregale-node-trace.cjs /tmp/gregale-node-trace-commands.json
//
// The commands file is {"commands": [...], "out": "<path>"}: the start and
// release commands the deployment runs. The trace finds the files those
// commands load and writes the list to out, last. Anything it cannot
// resolve with certainty writes no list, and the app ships whole. It never
// fails the build.

const fs = require('fs')
const path = require('path')
const { nodeFileTrace } = require('@vercel/nft')

const APP = process.cwd()
const NM = 'node_modules'
const MAX_SCRIPT_DEPTH = 4

class Unresolved extends Error {}

function log(msg) {
  process.stdout.write('Node dependency trace: ' + msg + '\n')
}

function readJSON(p) {
  return JSON.parse(fs.readFileSync(p, 'utf8'))
}

function existsFile(p) {
  try {
    return fs.statSync(p).isFile()
  } catch {
    return false
  }
}

// rel returns p relative to /app, or throws when it leaves /app.
function rel(p) {
  const r = path.relative(APP, p)
  if (r === '' || r.startsWith('..') || path.isAbsolute(r)) throw new Unresolved(`${p} is outside /app`)
  return r.split(path.sep).join('/')
}

// ---- commands -----------------------------------------------------------

// Characters a command may not hold: the trace reads commands as plain
// words, and anything a shell would expand, redirect or pipe is refused.
const UNSAFE = /[|;<>`'"\\(){}*?[\]~]|\$\(/

function words(command) {
  if (UNSAFE.test(command)) throw new Unresolved(`command ${JSON.stringify(command)} is not plain words`)
  return command.split(/\s+/).filter(Boolean)
}

const ASSIGNMENT = /^[A-Za-z_][A-Za-z0-9_]*=/

// resolveCommand adds the entry files command loads to entries.
function resolveCommand(command, ctx, depth) {
  if (depth > MAX_SCRIPT_DEPTH) throw new Unresolved('scripts nest too deeply')
  // `a && b` runs both.
  for (const part of command.split('&&')) {
    const w = words(part)
    if (w.length) resolveWords(w, ctx, depth)
  }
}

function resolveWords(w, ctx, depth) {
  let i = 0
  for (;;) {
    while (i < w.length && ASSIGNMENT.test(w[i])) i++
    if (w[i] === 'exec' || w[i] === 'env') {
      i++
      continue
    }
    break
  }
  if (i >= w.length) return
  const [head, ...args] = w.slice(i)
  switch (head) {
    case 'node':
    case 'nodejs':
      return resolveNode(args, ctx)
    case 'npm':
      return resolveNpm(args, ctx, depth)
    case 'pnpm':
    case 'yarn':
      return resolvePnpmYarn(head, args, ctx, depth)
    case 'npx':
      return resolveNpx(args, ctx, depth)
    case 'true':
    case ':':
      return
  }
  return resolveBin(head, args, ctx, depth)
}

// Node options whose value is a module the process loads before the entry.
const NODE_MODULE_OPTIONS = new Set(['-r', '--require', '--import', '--loader', '--experimental-loader'])
// Node options that take a separate value that is not a module.
const NODE_VALUE_OPTIONS = new Set(['--env-file', '--env-file-if-exists', '--conditions', '-C', '--title', '--inspect-port', '--max-old-space-size', '--stack-size', '--input-type'])

function resolveNode(args, ctx) {
  for (let i = 0; i < args.length; i++) {
    const a = args[i]
    if (a === '-e' || a === '--eval' || a === '-p' || a === '--print' || a === '-') throw new Unresolved('node evaluates inline code')
    const [flag, inline] = a.split(/=(.*)/s)
    if (NODE_MODULE_OPTIONS.has(flag)) {
      const spec = inline !== undefined ? inline : args[++i]
      if (spec === undefined) throw new Unresolved(`node ${flag} without a module`)
      ctx.entries.add(resolveModule(spec))
      continue
    }
    if (NODE_VALUE_OPTIONS.has(flag) && inline === undefined) {
      i++
      continue
    }
    if (a.startsWith('-')) continue
    ctx.entries.add(resolveScript(a))
    fileArgs(args.slice(i + 1), ctx)
    return
  }
  throw new Unresolved('node starts a REPL')
}

// resolveScript resolves the file node runs for a script argument: a file,
// or a directory through its package.json main or index.js, as node does.
function resolveScript(arg) {
  if (arg.startsWith('$')) throw new Unresolved(`node runs ${arg}`)
  const p = path.resolve(APP, arg)
  try {
    return require.resolve(p)
  } catch {
    throw new Unresolved(`node script ${arg} not found`)
  }
}

function resolveModule(spec) {
  try {
    return require.resolve(spec, { paths: [APP] })
  } catch {
    // An ESM-only package without a require condition: take its entry
    // points from package.json in the second pass.
    const pj = packageJSONFor(spec)
    if (pj) return pj
    throw new Unresolved(`module ${spec} not found`)
  }
}

function packageJSONFor(spec) {
  const parts = spec.split('/')
  const name = spec.startsWith('@') ? parts.slice(0, 2).join('/') : parts[0]
  const p = path.join(APP, NM, name, 'package.json')
  return existsFile(p) ? p : null
}

// fileArgs adds every argument that names an existing file or directory
// under /app as an entry: `react-router-serve ./build/server/index.js`.
function fileArgs(args, ctx) {
  for (const a of args) {
    if (a.startsWith('-') || a.startsWith('$') || ASSIGNMENT.test(a)) continue
    const p = path.resolve(APP, a)
    if (!p.startsWith(APP + path.sep)) continue
    try {
      ctx.entries.add(require.resolve(p))
    } catch {
      // Not a module path: a port, a host, a word.
    }
  }
}

function scripts() {
  try {
    return readJSON(path.join(APP, 'package.json')).scripts || {}
  } catch {
    return {}
  }
}

// runScript resolves a package.json script and its pre/post hooks.
function runScript(name, extra, ctx, depth) {
  const s = scripts()
  if (typeof s[name] !== 'string') throw new Unresolved(`no script ${name}`)
  for (const hook of ['pre' + name, name, 'post' + name]) {
    if (typeof s[hook] !== 'string') continue
    let body = s[hook]
    if (hook === name && extra.length) body += ' ' + extra.join(' ')
    resolveCommand(body, ctx, depth + 1)
  }
}

function stripFlags(args) {
  const out = []
  let rest = false
  for (const a of args) {
    if (rest) out.push(a)
    else if (a === '--') rest = true
    else if (!a.startsWith('-')) out.push(a)
  }
  return out
}

function resolveNpm(args, ctx, depth) {
  const a = stripFlags(args)
  if (a[0] === 'start' || a[0] === 'test') return runScript(a[0], a.slice(1), ctx, depth)
  if (a[0] === 'run' || a[0] === 'run-script') {
    if (!a[1]) throw new Unresolved('npm run without a script')
    return runScript(a[1], a.slice(2), ctx, depth)
  }
  if (a[0] === 'exec' || a[0] === 'x') return resolveNpx(a.slice(1), ctx, depth)
  throw new Unresolved(`npm ${a[0] || ''} is not a script`)
}

function resolvePnpmYarn(pm, args, ctx, depth) {
  const a = stripFlags(args)
  if (a[0] === 'run' || a[0] === 'run-script') {
    if (!a[1]) throw new Unresolved(`${pm} run without a script`)
    return runScript(a[1], a.slice(2), ctx, depth)
  }
  if (a[0] === 'exec' || a[0] === 'dlx') return resolveNpx(a.slice(1), ctx, depth)
  if (a[0] && typeof scripts()[a[0]] === 'string') return runScript(a[0], a.slice(1), ctx, depth)
  if (a[0]) return resolveBin(a[0], a.slice(1), ctx, depth)
  throw new Unresolved(`${pm} without a command`)
}

function resolveNpx(args, ctx, depth) {
  let i = 0
  while (i < args.length && args[i].startsWith('-')) i++
  if (i >= args.length) throw new Unresolved('npx without a command')
  return resolveBin(args[i], args.slice(i + 1), ctx, depth)
}

// Bins that run the command in their arguments.
const WRAPPERS = new Set(['cross-env', 'dotenv', 'env-cmd', 'dotenv-cli'])

function resolveBin(name, args, ctx, depth) {
  let link
  if (name.includes('/')) {
    link = path.resolve(APP, name)
    if (!link.startsWith(path.join(APP, NM, '.bin') + path.sep)) throw new Unresolved(`${name} is not a package bin`)
  } else {
    link = path.join(APP, NM, '.bin', name)
  }
  let target
  try {
    target = fs.realpathSync(link)
  } catch {
    throw new Unresolved(`${name} is not an installed bin`)
  }
  rel(target)
  ctx.entries.add(target)
  if (WRAPPERS.has(path.basename(name))) {
    // cross-env A=b node index.ts: the rest is a command.
    let i = 0
    while (i < args.length && (args[i].startsWith('-') || ASSIGNMENT.test(args[i]))) {
      if (args[i] === '--') {
        i++
        break
      }
      i++
    }
    if (i < args.length) resolveWords(args.slice(i), ctx, depth + 1)
    return
  }
  fileArgs(args, ctx)
}

// ---- trace ----------------------------------------------------------------

let stripTypes = null
try {
  stripTypes = require('module').stripTypeScriptTypes || null
} catch {}

async function trace(entries) {
  const appTS = []
  const readFile = async (p) => {
    let buf
    try {
      buf = fs.readFileSync(p)
    } catch {
      return null
    }
    if (/\.(c|m)?tsx?$/.test(p) && !p.includes(path.sep + NM + path.sep)) {
      appTS.push(p)
      if (!stripTypes || p.endsWith('x')) return buf
      try {
        return stripTypes(buf.toString('utf8'), { mode: 'strip' })
      } catch {
        return buf
      }
    }
    return buf
  }
  const opts = { base: APP, processCwd: APP, readFile, conditions: ['module-sync'] }
  let result = await nodeFileTrace([...entries], opts)
  // Second pass: every entry point a traced package declares, so a condition
  // the tracer does not pick still finds its file.
  const extra = packageEntryPoints(result.fileList).filter((f) => !result.fileList.has(f))
  if (extra.length) result = await nodeFileTrace([...entries, ...extra.map((f) => path.join(APP, f))], opts)
  for (const w of result.warnings) {
    const m = String((w && w.message) || w)
    // Only app code it cannot read can hide a dependency. A data file the
    // app reads (.env through dotenv, a template) is kept as an asset.
    const file = /Failed to parse (\S+)/.exec(m)
    if (file && /\.(c|m)?[jt]sx?$/.test(file[1]) && !file[1].includes(path.sep + NM + path.sep)) {
      throw new Unresolved(`cannot parse ${file[1]}`)
    }
  }
  if (appTS.some((p) => p.endsWith('x')) || (appTS.length && !stripTypes)) {
    throw new Unresolved('the app loads TypeScript this Node cannot strip')
  }
  return result.fileList
}

function packageEntryPoints(fileList) {
  const out = new Set()
  const collect = (dir, v) => {
    if (typeof v === 'string') {
      if (v.includes('*') || /\.d\.[cm]?ts$/.test(v)) return
      const f = path.posix.join(dir, v)
      if (f.startsWith(dir + '/') && existsFile(path.join(APP, f))) out.add(f)
    } else if (Array.isArray(v)) v.forEach((x) => collect(dir, x))
    else if (v && typeof v === 'object') Object.values(v).forEach((x) => collect(dir, x))
  }
  for (const f of fileList) {
    if (!f.startsWith(NM + '/') || !f.endsWith('/package.json')) continue
    let j
    try {
      j = readJSON(path.join(APP, f))
    } catch {
      continue
    }
    const dir = f.slice(0, -'/package.json'.length)
    collect(dir, j.main)
    collect(dir, j.module)
    collect(dir, j.exports)
  }
  return [...out]
}

// packageDir returns the package directory a node_modules path is in.
function packageDir(f) {
  const parts = f.split('/')
  let end = -1
  for (let i = 0; i < parts.length - 1; i++) if (parts[i] === NM) end = i
  if (end < 0 || end + 1 >= parts.length) return null
  const n = parts[end + 1].startsWith('@') ? end + 3 : end + 2
  return n <= parts.length ? parts.slice(0, n).join('/') : null
}

// optionalPackages returns the installed platform packages among the
// optionalDependencies of every traced package: native packages that
// packages load by a name built at runtime (@esbuild/linux-x64,
// @img/sharp-linux-x64). A platform package declares `os` or `cpu`; one
// that declares a `libc` without glibc is left out, since the runner base
// is Debian (glibc), though older npm releases install the musl builds too.
function platformPackage(j) {
  if (!j.os && !j.cpu) return false
  return !Array.isArray(j.libc) || j.libc.includes('glibc')
}

function optionalPackages(fileList) {
  const dirs = new Set()
  for (const f of fileList) {
    const d = packageDir(f)
    if (d) dirs.add(d)
  }
  const out = new Set()
  for (const d of dirs) {
    let j
    try {
      j = readJSON(path.join(APP, d, 'package.json'))
    } catch {
      continue
    }
    for (const name of Object.keys(j.optionalDependencies || {})) {
      let pj
      try {
        pj = require.resolve(name + '/package.json', { paths: [path.join(APP, d)] })
      } catch {
        continue
      }
      try {
        if (platformPackage(readJSON(pj))) out.add(rel(path.dirname(fs.realpathSync(pj))) + '/')
      } catch {}
    }
  }
  return out
}

// nativeFiles returns the Linux native files (ELF: `.node` addons, engine
// executables, shared libraries) inside every traced package. Packages pick
// them by a name built at runtime from the platform (Prisma's
// schema-engine-debian-openssl-3.0.x and libquery_engine-*.so.node), which
// the tracer cannot follow.
function nativeFiles(fileList) {
  const dirs = new Set()
  for (const f of fileList) {
    const d = packageDir(f)
    if (d) dirs.add(d)
  }
  const out = new Set()
  const elf = Buffer.from([0x7f, 0x45, 0x4c, 0x46])
  const walk = (dir) => {
    let entries
    try {
      entries = fs.readdirSync(path.join(APP, dir), { withFileTypes: true })
    } catch {
      return
    }
    for (const e of entries) {
      const f = dir + '/' + e.name
      if (e.isDirectory()) {
        if (e.name !== NM) walk(f)
      } else if (e.isFile() && isELF(path.join(APP, f), elf)) {
        out.add(f)
      }
    }
  }
  for (const d of dirs) walk(d)
  return out
}

function isELF(p, elf) {
  const head = Buffer.alloc(4)
  let fd
  try {
    fd = fs.openSync(p, 'r')
    return fs.readSync(fd, head, 0, 4, 0) === 4 && head.equals(elf)
  } catch {
    return false
  } finally {
    if (fd !== undefined) fs.closeSync(fd)
  }
}

function treeBytes(dir) {
  let n = 0
  let st
  try {
    st = fs.lstatSync(dir)
  } catch {
    return 0
  }
  if (st.isFile()) return st.size
  if (!st.isDirectory()) return 0
  for (const e of fs.readdirSync(dir)) n += treeBytes(path.join(dir, e))
  return n
}

function mb(b) {
  return Math.round(b / 1048576)
}

async function main() {
  const spec = readJSON(process.argv[2])
  const commands = (spec.commands || []).filter((c) => typeof c === 'string' && c.trim())
  if (!commands.length) throw new Unresolved('no commands')
  if (!fs.existsSync(path.join(APP, NM))) {
    log('no node_modules')
    return
  }
  if (fs.existsSync(path.join(APP, '.pnp.cjs'))) throw new Unresolved("Yarn Plug'n'Play install")
  const ctx = { entries: new Set() }
  for (const c of commands) resolveCommand(c, ctx, 0)
  const fileList = await trace(ctx.entries)
  const keep = new Set()
  for (const f of fileList) if (f.startsWith(NM + '/')) keep.add(f)
  for (const d of optionalPackages(fileList)) keep.add(d)
  for (const f of nativeFiles(fileList)) keep.add(f)
  let kept = 0
  for (const f of keep) kept += treeBytes(path.join(APP, f))
  const installed = treeBytes(path.join(APP, NM))
  const out = spec.out
  const tmp = out + '.tmp'
  fs.writeFileSync(tmp, JSON.stringify({ version: 1, commands, keep: [...keep].sort() }) + '\n')
  fs.renameSync(tmp, out)
  log(`the app loads ${mb(kept)} MB of its ${mb(installed)} MB of node_modules (${keep.size} paths), traced from ${commands.map((c) => JSON.stringify(c)).join(' and ')}`)
}

main().catch((err) => {
  if (err instanceof Unresolved) log(`not applied, the app ships all of node_modules: ${err.message}`)
  else log(`not applied, the app ships all of node_modules: ${(err && err.message) || err}`)
})
