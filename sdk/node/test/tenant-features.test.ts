import test from 'node:test';
import assert from 'node:assert/strict';

import { GREGALE_PLATFORM_TENANT_FEATURES_HEADER, tenantHasFeature } from '../src/index.js';

// ADR-20261221215854: the app asks whether the verified customer has a plan
// feature; anything Gregale did not say is a no.
const cases: [string | undefined, string, boolean][] = [
  ['exports,sso', 'exports', true],
  ['exports, sso', 'sso', true],
  ['exports,sso', 'export', false],
  ['*', 'exports', true],
  ['-', 'exports', false],
  ['-', '-', false],
  ['*', '*', false],
  ['*,exports', 'sso', false],
  ['', 'exports', false],
  [undefined, 'exports', false],
];

test('tenantHasFeature reads Web, Node and Express requests', () => {
  for (const [value, feature, want] of cases) {
    const web = new Headers(value === undefined ? {} : { [GREGALE_PLATFORM_TENANT_FEATURES_HEADER]: value });
    const node = value === undefined ? {} : { 'x-faas-platform-tenant-features': value };
    for (const request of [web, { headers: web }, { headers: node }, node]) {
      assert.equal(tenantHasFeature(request, feature), want, `${value} ${feature}`);
    }
    assert.equal(tenantHasFeature(new Request('https://app.example/', { headers: web }), feature), want);
  }
  assert.equal(tenantHasFeature({ headers: { 'x-faas-platform-tenant-features': ['exports', 'sso'] } }, 'exports'), false);
});
