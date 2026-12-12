// The automod answers ../vectors/automod.json as every Uplink library must.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import {
  automodText, automodWords, messageOf,
  automodCheck, automodCheckName, automodRulesOf, automodRulesJson, AUTOMOD_DEFAULT, AutomodApproval, Keys, Roster, SpaceAutomod, toHex,
} from '../src/index.ts';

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

test('the signed rules and approval, byte for byte', () => {
  const core = JSON.parse(readFileSync(new URL('../../vectors/core.json', import.meta.url), 'utf8'));
  const keys = Keys.fromHex(core.keys[v.signed.key].scalar);
  const s = v.signed;
  const a = SpaceAutomod.fromJson(s.rules.packet)!;
  assert.equal(new TextDecoder().decode(SpaceAutomod.signedBytes(s.room, a.rules, a.version, a.by, a.byKey)), s.rules.bytes);
  const roster = Roster.first(keys.publicHex, 'circle');
  assert.ok(a.trustedFor(s.room, roster));
  assert.ok(!a.trustedFor('another-room', roster));
  assert.deepEqual(a.toJson(), s.rules.packet);
  const ok = AutomodApproval.fromJson(s.approval.packet)!;
  assert.equal(new TextDecoder().decode(AutomodApproval.signedBytes(s.room, ok.id, ok.edited, ok.by, ok.byKey, ok.words)), s.approval.bytes);
  assert.ok(ok.signedIn(s.room) && !ok.signedIn('another-room'));
  assert.deepEqual(ok.toJson(), s.approval.packet);
  assert.deepEqual(AutomodApproval.sign(s.room, ok.id, ok.edited, s.approval.text, keys), ok);
  assert.ok(ok.covers(ok.edited, s.approval.text) && !ok.covers(ok.edited, 'other words') && !ok.covers(ok.edited + 1, s.approval.text));
  const e = SpaceAutomod.fromJson(s.epoch.packet)!;
  assert.equal(new TextDecoder().decode(SpaceAutomod.signedBytes(s.room, e.rules, e.version, e.by, e.byKey, e.epoch, e.epochSig)), s.epoch.bytes);
  assert.ok(e.trustedFor(s.room, roster) && !e.trustedFor('another-room', roster));
  assert.deepEqual(e.toJson(), s.epoch.packet);
  assert.deepEqual(SpaceAutomod.next(s.room, e.rules, SpaceAutomod.fromJson(s.kinds.packet), true, keys, e.epoch), e);
  const k = SpaceAutomod.fromJson(s.kinds.packet)!;
  assert.equal(new TextDecoder().decode(SpaceAutomod.signedBytes(s.room, k.rules, k.version, k.by, k.byKey)), s.kinds.bytes);
  assert.ok(k.trustedFor(s.room, roster));
  assert.deepEqual(k.rules.kinds, { threat: 'block', harassment: 'allow', profanity: 'hold' });
  assert.deepEqual(k.toJson(), s.kinds.packet);
});

test('a kind set on its own: only the kinds, only the actions; none set is none sent', () => {
  const r = automodRulesOf({ cat: { slur: 'hold', custom: 'block', spam: 'loud', toString: 'block' } });
  assert.deepEqual(r.kinds, { slur: 'hold' });
  assert.equal('cat' in automodRulesJson(AUTOMOD_DEFAULT), false);
  assert.equal('cat' in automodRulesJson({ ...AUTOMOD_DEFAULT, kinds: {} }), false);
  assert.deepEqual(automodRulesOf(automodRulesJson(r)), r);
});

test('every copy of the lexicon is the lexicon', () => {
  const r = spawnSync(process.execPath, [new URL('../../automod/build.mjs', import.meta.url).pathname, '--check']);
  assert.equal(r.status, 0, String(r.stderr));
});

test('rules at the highest version: no admin goes past them, the owner does; nobody else starts an epoch', () => {
  const [owner, admin] = [Keys.generate(), Keys.generate()];
  const roster = Roster.first(owner.publicHex, 'text').next();
  roster.grantAdmin(owner, admin.id);
  const room = 'room';
  const top = SpaceAutomod.sign(room, { ...AUTOMOD_DEFAULT, level: 'off' }, Number.MAX_SAFE_INTEGER, admin);
  assert.ok(top.trustedFor(room, roster));
  assert.throws(() => SpaceAutomod.next(room, AUTOMOD_DEFAULT, top, false, admin, 1000), /only the owner/);
  const first = SpaceAutomod.next(room, AUTOMOD_DEFAULT, top, true, owner, 1000);
  assert.ok(first.newerThan(top) && !top.newerThan(first) && first.trustedFor(room, roster));
  const on = SpaceAutomod.next(room, AUTOMOD_DEFAULT, first, false, admin, 5000);
  assert.deepEqual([on.epoch, on.version, on.trustedFor(room, roster), on.newerThan(first)], [1000, 2, true, true]);
  assert.equal(SpaceAutomod.next(room, AUTOMOD_DEFAULT, on, true, owner, 10).epoch, 1001, 'a clock that is behind');
  const es = (k: Keys, where: string) => toHex(k.sign(SpaceAutomod.epochMessage(k.publicHex, where, 2000)));
  for (const sig of [es(admin, room), first.epochSig!, es(owner, 'another')])
    assert.ok(!SpaceAutomod.sign(room, AUTOMOD_DEFAULT, 1, admin, 2000, sig).trustedFor(room, roster));
  const j = first.toJson();
  for (const bad of [{ ...j, e: 0 }, { ...j, es: undefined }, { ...j, e: undefined }, { ...j, es: 'no' }]) assert.equal(SpaceAutomod.fromJson(bad), null);
});

test('what is read of a message, and an approval is of', () => {
  for (const c of v.texts) {
    const text = automodText(messageOf(c.message, 'someone')!);
    assert.equal(text, c.text, c.about);
    assert.equal(automodWords(text), c.h, c.about);
  }
});
