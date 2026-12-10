// Every library reproduces ../vectors/core.json, written by the Rust core and checked against the app's own code.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  Keys, Roster, Space, conversationKey, derive, fromHex, open, sealWithNonce, signInMessage, stringify, toHex, utf8,
  verify, embedsOf, embedJson, messageOf, messageJson, checkEmbed, permToWrite, Role,
} from '../src/index.ts';

const v = JSON.parse(readFileSync(new URL('../../vectors/core.json', import.meta.url), 'utf8'));

test('keys and names', () => {
  for (const k of v.keys) {
    const keys = Keys.fromHex(k.scalar);
    assert.equal(keys.publicHex, k.public);
    assert.equal(keys.id, k.id);
  }
});

test('the conversation key, from both ends', () => {
  const [a, b] = v.keys.map((k: { scalar: string }) => Keys.fromHex(k.scalar));
  assert.equal(toHex(conversationKey(a, b.public)), v.conversation_key);
  assert.equal(toHex(conversationKey(b, a.public)), v.conversation_key);
});

test('derived keys', () => {
  for (const d of v.derive) assert.equal(toHex(derive(fromHex(d.key), d.label)), d.out);
});

test('signatures: the same bytes, and the vector verifies', () => {
  const s = v.signature;
  const keys = v.keys.map((k: { scalar: string }) => Keys.fromHex(k.scalar)).find((k: Keys) => k.publicHex === s.key);
  assert.equal(toHex(keys.sign(fromHex(s.message))), s.sig);
  assert.ok(verify(fromHex(s.key), fromHex(s.message), fromHex(s.sig)));
  assert.ok(!verify(fromHex(s.key), utf8('another message'), fromHex(s.sig)));
});

test('signing in to the hub', () => {
  const n = fromHex(v.sign_in.nonce);
  assert.equal(toHex(signInMessage(n)), v.sign_in.v1_message);
  assert.equal(toHex(signInMessage(n, v.sign_in.v2_host)), v.sign_in.v2_message);
});

test('a space and its link', () => {
  const s = v.space;
  const space = new Space({ seed: s.seed, name: s.name, owner: s.owner, kind: s.kind });
  assert.equal(space.link, s.link);
  assert.equal(space.room, s.room);
  assert.equal(space.token, s.token);
  assert.equal(toHex(space.key), s.key);
  assert.equal(space.chatRoom, s.chat_room);
  assert.equal(space.chatToken, s.chat_token);
  const ro = space.readOnlyRoom()!;
  assert.equal(ro.room, s.read_only_room);
  assert.equal(ro.base, s.read_only_base);
  assert.ok(Space.fromLink(s.link).equals(space));
  assert.ok(Space.fromLink(s.link.split('#')[1]).equals(space));
  const away = space.onRelay('Relay.Example.com');
  assert.ok(Space.fromLink(away.link).equals(away));
  assert.equal(away.relay, 'relay.example.com');
  assert.throws(() => Space.fromLink('https://satellite.im/join/#nope'));
});

test('sealing', () => {
  const s = v.seal;
  const sealed = sealWithNonce(fromHex(s.key), fromHex(s.nonce), utf8(s.clear));
  assert.equal(toHex(sealed), s.sealed);
  assert.equal(new TextDecoder().decode(open(fromHex(s.key), sealed)!), s.clear);
  const bent = sealed.slice();
  bent[20]! ^= 1;
  assert.equal(open(fromHex(s.key), bent), null);
});

test('a signed roster: read, believed, and written back to the same bytes', () => {
  const r = Roster.fromJson(v.roster.json)!;
  assert.ok(r);
  assert.equal(new TextDecoder().decode(r.signedBytes()), v.roster.signed);
  assert.ok(r.trustedFor(v.roster.owner));
  assert.deepEqual(JSON.parse(stringify(r.toJson())), v.roster.json);
  const owner = Keys.fromHex(v.keys[0].scalar);
  const again = Roster.fromJson(v.roster.json)!;
  again.sig = null;
  assert.equal(again.signedBy(owner).sig, v.roster.json.s, 'RFC 6979: the same signature');
});

test('the comment permission: who writes where, and which messages are taken', () => {
  const c = v.comment;
  const r = Roster.fromJson(c.json)!;
  assert.equal(new TextDecoder().decode(r.signedBytes()), c.signed);
  assert.ok(r.trustedFor(c.owner));
  assert.deepEqual(JSON.parse(stringify(r.toJson())), c.json);
  for (const x of c.can) {
    assert.equal(r.can(x.id, 'chat'), x.chat, `chat ${x.id}`);
    assert.equal(r.can(x.id, 'comment'), x.comment, `comment ${x.id}`);
  }
  for (const m of c.messages) {
    const msg = messageOf(m.json, m.from)!;
    assert.equal(r.can(m.from, permToWrite(msg.thread != null)), m.taken, `${m.json.id} from ${m.from}`);
  }
  for (const kind of ['voice', 'text', 'files'] as const)
    assert.ok(Role.defaultsFor(kind).every((x) => !x.perms.has('comment')), 'a new space’s roles don’t name it');
});

test('embeds: cards read as the core reads them', () => {
  for (const c of v.embeds.cases) assert.deepEqual(embedsOf(c.em).map(embedJson), c.read);
});

test('embeds: messages with cards, read and written', () => {
  for (const c of v.embeds.messages) {
    const m = messageOf(c.json, 'someone')!;
    assert.equal(m.text, c.text);
    assert.deepEqual(m.embeds.map(embedJson), c.json.em);
    assert.deepEqual(messageJson(m), c.json);
  }
});

test('embeds: what a reader would leave off is refused', () => {
  checkEmbed({ kind: 'trade', title: 'BTC long', link: 'https://x.example/t/1', fields: [{ name: 'Entry', value: '1' }], actions: [{ label: 'Open', id: 'open' }] });
  for (const bad of [
    { kind: 'Trade', title: 'x' },
    { kind: 'trade' },
    { kind: 'trade', title: 'x', link: 'http://x.example' },
    { kind: 'trade', title: 'x', link: 'tradeapp://t/1' },
    { kind: 'trade', title: 'x', color: 'green' },
    { kind: 'trade', title: 'x', actions: [{ label: 'Open' }] },
    { kind: 'trade', title: 'x', data: [1] as unknown as Record<string, unknown> },
    { kind: 'trade', title: 'x', data: { a: 'x'.repeat(2048) } },
  ])
    assert.throws(() => checkEmbed(bad), JSON.stringify(bad));
});
