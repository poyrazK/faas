// Bundles trace.js and @vercel/nft into trace.cjs (ADR-20261130205742).
// Run through `make node-trace-bundle`: it installs the locked
// dependencies with `npm ci` first. The bundle's first line records the
// SHA-256 of package-lock.json, trace.js and this file, which a Go test
// checks.
import { build } from 'esbuild'
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'

const hash = createHash('sha256')
for (const name of ['package-lock.json', 'trace.js', 'build.mjs']) hash.update(readFileSync(name))
const inputs = hash.digest('hex')

const result = await build({
  entryPoints: ['trace.js'],
  bundle: true,
  platform: 'node',
  target: 'node18',
  format: 'cjs',
  minify: true,
  legalComments: 'none',
  write: false,
  // The bundle runs alone in the build, with no node_modules of its own:
  // everything nft loads must be inside it. node-pre-gyp's publishing code
  // requires these lazily, and tracing never reaches it.
  external: ['mock-aws-s3', 'aws-sdk', 'nock'],
  // node-pre-gyp requires its commands by a computed name, which pulls its
  // whole lib/ in, an HTML page among them.
  loader: { '.html': 'empty' },
  logLevel: 'warning',
})
const body = result.outputFiles[0].text
writeFileSync('trace.cjs', `// gregale-node-trace inputs-sha256=${inputs}\n` + body)
console.log(`trace.cjs: ${(Buffer.byteLength(body) / 1024).toFixed(0)} KiB`)
