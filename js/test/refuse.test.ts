// Every library refuses what is in ../vectors/refuse.json: keys, points, signatures and sealed packets that are not
// what they should be. One wrong answer here is two libraries reading one input two ways.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { Keys, fromHex, open, verify } from '../src/index.ts';

const v = JSON.parse(readFileSync(new URL('../../vectors/refuse.json', import.meta.url), 'utf8'));

test('what must be refused is', () => {
  const mine = Keys.fromHex(v.scalar);
  for (const c of v.hex_scalar) assert.throws(() => Keys.fromHex(c.in), `hex_scalar ${c.what}`);
  for (const c of v.scalar_bytes) assert.throws(() => Keys.fromScalar(fromHex(c.hex)), `scalar_bytes ${c.what}`);
  for (const c of v.agree) assert.throws(() => mine.agree(fromHex(c.pub)), `agree ${c.what}`);
  for (const c of v.verify) assert.equal(verify(fromHex(c.key), fromHex(c.msg), fromHex(c.sig)), false, `verify ${c.what}`);
  for (const c of v.open) assert.equal(open(fromHex(c.key), fromHex(c.sealed)), null, `open ${c.what}`);
});

test('hex is hex digits and nothing else, whatever the engine reads', () => {
  for (const bad of ['١'.repeat(64), 'ı'.repeat(32), '１'.repeat(64), '0x00', ' 00', '0'])
    assert.throws(() => fromHex(bad), JSON.stringify(bad));
  assert.deepEqual([...fromHex('00fFAa')], [0, 255, 170]);
});
