// Bundles trace.js and @vercel/nft into trace.cjs (ADR-20261130205742).
// Run through `make node-trace-bundle`: it installs the locked
// dependencies with `npm ci` first. The bundle's first line records the
// SHA-256 of package-lock.json and trace.js, which a Go test checks.
import { build } from 'esbuild'
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'

const hash = createHash('sha256')
hash.update(readFileSync('package-lock.json'))
hash.update(readFileSync('trace.js'))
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
  // nft's optional native helpers are never needed to trace.
  external: ['@mapbox/node-pre-gyp', 'mock-aws-s3', 'aws-sdk', 'nock'],
  logLevel: 'warning',
})
const body = result.outputFiles[0].text
writeFileSync('trace.cjs', `// gregale-node-trace inputs-sha256=${inputs}\n` + body)
console.log(`trace.cjs: ${(Buffer.byteLength(body) / 1024).toFixed(0)} KiB`)
