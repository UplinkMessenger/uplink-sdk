// The automod answers ../vectors/automod.json as every Uplink library must.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { automodCheck, automodCheckName, automodRulesOf, automodRulesJson, AUTOMOD_DEFAULT } from '../src/index.ts';

const v = JSON.parse(readFileSync(new URL('../../vectors/automod.json', import.meta.url), 'utf8'));

test('messages', () => {
  for (const c of v.messages) {
    const got = automodCheck(c.text, automodRulesOf(c.rules ?? {}));
    const categories = [...new Set(got.reasons.map((r) => r.category))].sort();
    assert.deepEqual({ action: got.action, severity: got.severity, categories }, { action: c.action, severity: c.severity, categories: c.categories }, JSON.stringify(c.text));
  }
});

test('names', () => {
  for (const c of v.names) {
    const got = automodCheckName(c.name, automodRulesOf(c.rules ?? {}));
    assert.equal(got.ok, c.ok, JSON.stringify(c.name));
    if (!c.ok) assert.equal(got.category, c.category, JSON.stringify(c.name));
  }
});

test('rules on the wire: what is missing or not understood is the default', () => {
  assert.deepEqual(automodRulesOf(null), AUTOMOD_DEFAULT);
  assert.deepEqual(automodRulesOf({ l: 'loud', n: 'yes', ai: 'all' }), AUTOMOD_DEFAULT);
  const r = automodRulesOf({ l: 'strict', b: [' a ', 7, '', 'b'], h: ['c'], n: false, ai: 'act' });
  assert.deepEqual(r, { level: 'strict', block: ['a', 'b'], hold: ['c'], names: false, ai: 'act' });
  assert.deepEqual(automodRulesOf(automodRulesJson(r)), r);
  assert.equal(automodRulesOf({ b: Array.from({ length: 300 }, (_, i) => `w${i}`) }).block.length, 200);
});

test('a reason hides the middle of the word found', () => {
  const v = automodCheck('n1gg3r');
  assert.equal(v.reasons[0]!.match, 'n****r');
});
