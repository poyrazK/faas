import test from 'node:test';
import assert from 'node:assert/strict';
import * as stable from '../src/flags.js';
import * as preview from '../src/preview.js';

// ADR-20261210122852 §3: the deprecated preview names stay the stable entry's
// own values, so instanceof and mixed imports keep working.
test('preview flags aliases are the stable flags entry', () => {
  assert.equal(preview.GregaleFlags, stable.GregaleFlags);
  assert.equal(preview.evaluateFlag, stable.evaluateFlag);
  assert.equal(preview.GREGALE_FLAG_CONTEXT_HEADER, stable.GREGALE_FLAG_CONTEXT_HEADER);
  const bundle: stable.FlagsBundle | undefined = undefined as preview.FlagsBundle | undefined;
  assert.equal(bundle, undefined);
});

test('package.json exports the stable flags entry', async () => {
  const { readFile } = await import('node:fs/promises');
  const pkg = JSON.parse(await readFile(new URL('../../package.json', import.meta.url), 'utf8'));
  assert.deepEqual(pkg.exports['./flags'], { types: './dist/flags.d.ts', import: './dist/flags.js' });
});
