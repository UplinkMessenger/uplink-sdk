// Every library refuses what is in ../vectors/refuse.json: keys, points, signatures and sealed packets that are not
// what they should be. One wrong answer here is two libraries reading one input two ways.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { Keys, Role, Roster, fromHex, open, openSigned, parse, verify } from '../src/index.ts';

const v = JSON.parse(readFileSync(new URL('../../vectors/refuse.json', import.meta.url), 'utf8'));

test('what must be refused is', () => {
  const mine = Keys.fromHex(v.scalar);
  for (const c of v.hex_scalar) assert.throws(() => Keys.fromHex(c.in), `hex_scalar ${c.what}`);
  for (const c of v.scalar_bytes) assert.throws(() => Keys.fromScalar(fromHex(c.hex)), `scalar_bytes ${c.what}`);
  for (const c of v.agree) assert.throws(() => mine.agree(fromHex(c.pub)), `agree ${c.what}`);
  for (const c of v.verify) assert.equal(verify(fromHex(c.key), fromHex(c.msg), fromHex(c.sig)), false, `verify ${c.what}`);
  for (const c of v.signed) assert.equal(openSigned(c.clear, c.kind, v.signed_room), null, `signed ${c.what}`);
  for (const c of v.role_reads) assert.equal(Role.fromJson(parse(c.json)) !== null, c.reads, `role ${c.what}`);
  for (const c of v.open) assert.equal(open(fromHex(c.key), fromHex(c.sealed)), null, `open ${c.what}`);
});

test('hex is hex digits and nothing else, whatever the engine reads', () => {
  for (const bad of ['١'.repeat(64), 'ı'.repeat(32), '１'.repeat(64), '0x00', ' 00', '0'])
    assert.throws(() => fromHex(bad), JSON.stringify(bad));
  assert.deepEqual([...fromHex('00fFAa')], [0, 255, 170]);
});

test("an admin taken away doesn't come back", () => {
  const o = v.roster_order;
  const roster = (text: string) => Roster.fromJson(parse(text))!;
  for (const [name, t] of Object.entries<string>(o.believed)) assert.ok(roster(t).trustedIn(o.owner, o.room), name);
  for (const [name, t] of Object.entries<string>(o.not_believed)) assert.ok(!roster(t).trustedIn(o.owner, o.room), name);
  for (const c of o.takes)
    assert.equal(roster(o.believed[c.next]).replaces(roster(o.believed[c.held])), c.takes, `${c.held}, then ${c.next}`);
});
