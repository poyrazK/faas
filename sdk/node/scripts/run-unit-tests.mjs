#!/usr/bin/env node
// Runs every compiled unit test under dist-test/test (run `npm run test:build`
// first) except smoke.test.js, which needs the fakeapid fixture and runs as
// `npm run test:smoke`. Globbing instead of listing files keeps a new test
// from silently staying out of CI.
import { spawnSync } from 'node:child_process';
import { readdirSync } from 'node:fs';
import { join, relative } from 'node:path';

const root = 'dist-test/test';
const excluded = new Set(['smoke.test.js']);

function walk(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = join(directory, entry.name);
    if (entry.isDirectory()) return walk(path);
    return entry.name.endsWith('.test.js') && !excluded.has(relative(root, path)) ? [path] : [];
  });
}

const files = walk(root).sort();
if (files.length === 0) {
  console.error(`run-unit-tests: no tests under ${root}; run npm run test:build first`);
  process.exit(1);
}
const result = spawnSync(process.execPath, ['--test', '--test-concurrency=1', ...files], { stdio: 'inherit' });
process.exit(result.status ?? 1);
