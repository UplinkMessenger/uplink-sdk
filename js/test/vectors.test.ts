// Every library reproduces ../vectors/core.json, written by the Rust core and checked against the app's own code.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  Keys, Roster, Space, conversationKey, derive, fromHex, open, sealWithNonce, signInMessage, stringify, toHex, utf8,
  verify, embedsOf, embedJson, messageOf, messageJson, checkEmbed, permToWrite, Role, embedLink, openSigned, parse, signPacket,
} from '../src/index.ts';

const text = readFileSync(new URL('../../vectors/core.json', import.meta.url), 'utf8');
const v = JSON.parse(text);

test('the strict reader reads the vectors as JSON.parse does', () => {
  assert.deepEqual(parse(text), v);
});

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

test('signed packets: the same text, read back to their writer, and nothing else read', () => {
  const s = v.signed_packets;
  const keys = Keys.fromHex(v.keys[0].scalar);
  for (const p of s.packets) {
    assert.equal(signPacket(keys, s.room, p.kind, p.fields), p.packet);
    const { fields, writer } = openSigned(p.packet, p.kind, s.room)!;
    assert.equal(writer, p.writer);
    assert.deepEqual(fields, { ...p.fields, k: keys.publicHex });
  }
  for (const r of s.reads) assert.equal(openSigned(r.packet, r.kind, r.room) !== null, r.reads, `${r.kind} in ${r.room}: ${r.packet}`);
});

test('rosters of form 2: believed in their own space alone, and written back to the same bytes', () => {
  const { owner, room, rosters } = v.rosters_v2;
  const signers = v.keys.map((k: { scalar: string }) => Keys.fromHex(k.scalar));
  for (const x of rosters) {
    const r = Roster.fromJson(x.json)!;
    assert.deepEqual([r.epoch, r.version, r.room], [x.epoch, x.version, room]);
    assert.equal(new TextDecoder().decode(r.signedBytes()), x.signed);
    assert.equal(stringify(r.toJson()), JSON.stringify(x.json));
    assert.ok(r.trustedIn(owner, room));
    assert.ok(!r.trustedIn(owner, 'cd'.repeat(16)) && !r.trustedFor(owner));
    const signer = signers.find((k: Keys) => k.id === r.by)!;
    assert.deepEqual(r.signedBy(signer).toJSON(), x.json, 'RFC 6979: the same signatures');
  }
});

test('JSON text: what is a roster, a message, a card\'s link', () => {
  const { owner, room } = v.rosters_v2;
  for (const c of v.reads.rosters) assert.equal(Roster.fromJson(parse(c.text))?.trustedIn(owner, room) ?? false, c.reads, c.text);
  for (const c of v.reads.messages) {
    const m = messageOf(parse(c.text), 'someone');
    assert.equal(m !== null, c.reads, c.text);
    assert.equal(m?.text ?? null, c.words);
    assert.equal(m?.thread ?? null, c.thread);
  }
  for (const t of v.reads.not_json) assert.throws(() => parse(t), SyntaxError, t);
  for (const c of v.reads.links) assert.equal(embedLink(c.link) !== null, c.ok, JSON.stringify(c.link));
});
