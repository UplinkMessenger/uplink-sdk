import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  Hub, type HubEvent, Keys, SpaceChat, depth, messageOf, ReadOnlyRoom, Role, Roster, Space, VERSION_MOST, TIME_MOST, type WebSocketLike, cut, embedOf, hostOf, intIn,
  isFormat, isLocal, open, parse, randomBytes, seal, stringify, timeOf, trim, verify,
} from '../src/index.ts';
import { REFUSED_MOST, Refused } from '../src/refused.ts';

test('seals and opens', () => {
  const key = randomBytes(32);
  const sealed = seal(key, 'hello');
  assert.equal(new TextDecoder().decode(open(key, sealed)!), 'hello');
  assert.equal(open(randomBytes(32), sealed), null);
});

test('signs and verifies', () => {
  const k = Keys.generate();
  const sig = k.sign('words');
  assert.ok(verify(k.public, 'words', sig));
  assert.ok(!verify(k.public, 'other', sig));
  assert.equal(k.id.length, 32);
  assert.equal(Keys.fromHex(k.scalarHex).publicHex, k.publicHex);
});

test('a link comes back as the space', () => {
  const k = Keys.generate();
  const s = Space.create('Global chat ✓', k);
  assert.ok(Space.fromLink(s.link).equals(s));
  const v = Space.create('x').withKind('voice').onRelay('relay.example.com');
  assert.ok(Space.fromLink(v.link).equals(v));
  assert.equal(s.ownerId, k.id);
});

test('the owner signs and is believed; a stranger is not', () => {
  const owner = Keys.generate();
  const r = Roster.first(owner.publicHex, 'text');
  const n = r.next();
  n.banned.add('00'.repeat(16));
  const s = n.signedBy(owner);
  assert.ok(s.trustedFor(owner.publicHex));
  assert.ok(!s.can('00'.repeat(16), 'chat'));
  assert.ok(Roster.fromJson(JSON.parse(JSON.stringify(s)))!.trustedFor(owner.publicHex));
  assert.ok(!r.next().signedBy(Keys.generate()).trustedFor(owner.publicHex));
});

test('admins need the owner\'s grant', () => {
  const owner = Keys.generate();
  const admin = Keys.generate();
  const n = Roster.first(owner.publicHex, 'text').next();
  n.grantAdmin(owner, admin.id);
  const s = n.signedBy(owner);
  assert.ok(s.trustedFor(owner.publicHex));
  assert.ok(s.canManage(admin.id));
  assert.equal(s.roleOf(admin.id).id, Role.ADMIN);
  const forged = Roster.first(owner.publicHex, 'text').next();
  forged.assigned.set(admin.id, Role.ADMIN);
  assert.ok(!forged.signedBy(owner).trustedFor(owner.publicHex));
});

test('a read-only room\'s grants are signed', () => {
  const owner = Keys.generate();
  const ro = Space.create('News', owner).readOnlyRoom()!;
  assert.ok(ro instanceof ReadOnlyRoom);
  ro.grant(owner, 'ab'.repeat(16));
  assert.equal(ro.grantsVersion, 1);
  assert.ok(ro.grantsSig);
  assert.throws(() => ro.grant(Keys.generate(), 'cd'.repeat(16)));
  assert.equal(Space.create('No owner').readOnlyRoom(), null);
});

const feedRoom = 'ab'.repeat(16);

test('form two is good in its own space alone', () => {
  const owner = Keys.generate();
  const s = Roster.firstIn(owner.publicHex, 'text', feedRoom).nextBy(owner.id).signedBy(owner);
  assert.deepEqual([s.epoch, s.version], [1, 1]);
  assert.ok(s.trustedIn(owner.publicHex, feedRoom));
  assert.ok(!s.trustedIn(owner.publicHex, 'cd'.repeat(16)));
  assert.ok(!s.trustedFor(owner.publicHex));
  assert.ok(Roster.fromJson(parse(JSON.stringify(s)))!.trustedIn(owner.publicHex, feedRoom));
});

test('a grant in form two names its space', () => {
  const owner = Keys.generate();
  const admin = Keys.generate();
  const lobby = Roster.firstIn(owner.publicHex, 'text', 'cd'.repeat(16)).nextBy(owner.id);
  lobby.grantAdmin(owner, admin.id);
  assert.ok(lobby.signedBy(owner).canManage(admin.id));
  // The lobby's grant carried into a roster the admin signs for the feed is not believed there.
  const feed = Roster.firstIn(owner.publicHex, 'text', feedRoom).next();
  feed.assigned.set(admin.id, Role.ADMIN);
  feed.adminGrants.set(admin.id, lobby.adminGrants.get(admin.id)!);
  feed.version = 1000;
  assert.ok(!feed.signedBy(admin).trustedIn(owner.publicHex, feedRoom));
});

test('the owner always wins', () => {
  const owner = Keys.generate();
  const admin = Keys.generate();
  const granted = Roster.firstIn(owner.publicHex, 'text', feedRoom).nextBy(owner.id);
  granted.grantAdmin(owner, admin.id);
  const r = granted.signedBy(owner);
  // An admin jumps to the ceiling: believed, and nothing an admin signs can follow it.
  const jump = r.nextBy(admin.id);
  jump.version = VERSION_MOST;
  const frozen = jump.signedBy(admin);
  assert.ok(frozen.trustedIn(owner.publicHex, feedRoom) && frozen.newerThan(r));
  assert.throws(() => frozen.nextBy(admin.id));
  assert.equal(frozen.next().version, VERSION_MOST);
  // The owner's next starts a new epoch, which replaces it; the admin's frozen roster said again does not.
  const back = frozen.nextBy(owner.id).signedBy(owner);
  assert.deepEqual([back.epoch, back.version], [2, 1]);
  assert.ok(back.trustedIn(owner.publicHex, feedRoom) && back.newerThan(frozen) && !frozen.newerThan(back));
  // An admin can't start an epoch of their own.
  const own = back.nextBy(admin.id);
  own.epoch = 3;
  assert.ok(!own.signedBy(admin).trustedIn(owner.publicHex, feedRoom));
});

test('form one never replaces a signed form two', () => {
  const owner = Keys.generate();
  const first = Roster.firstIn(owner.publicHex, 'text', feedRoom);
  const n = Roster.first(owner.publicHex, 'text').next();
  n.version = 50;
  const one = n.signedBy(owner);
  assert.ok(one.trustedIn(owner.publicHex, feedRoom));
  assert.ok(!one.newerThan(first.nextBy(owner.id).signedBy(owner)));
  // Over an unsigned first roster of form 2 (a space's start), the app's form 1 is taken.
  assert.ok(one.newerThan(first));
});

test('a roster is read strictly', () => {
  const owner = Keys.generate();
  const good = stringify(Roster.firstIn(owner.publicHex, 'text', feedRoom).nextBy(owner.id).signedBy(owner).toJson());
  assert.ok(Roster.fromJson(parse(good)));
  for (const [from, to] of [
    ['"v":1', '"v":1.0'], ['"v":1', `"v":${VERSION_MOST + 1}`], ['"e":1', '"e":-1'], ['"e":1', '"e":0'], ['"r":30', '"r":10.5'],
    ['"b":[]', '"b":["Not an id"]'], ['"b":[]', '"b":null'], ['"a":{}', `"a":{"${'ab'.repeat(16)}":1}`], ['"a":{}', '"a":1.0'],
    ['"sv":2', '"sv":3'], ['"sv":2', '"sv":2.0'], ['"sv":2,', ''], ['"n":"member"', '"n":1'], ['"id":"admin"', '"id":1'],
  ] as const) {
    assert.ok(good.includes(from), from);
    assert.equal(Roster.fromJson(parse(good.replace(from, to))), null, to);
  }
});

test('the strict reader: what JSON is, and which numbers are integers', () => {
  const same = ' {"a":[1,-2,1.5,"\\u00e9\\ud83d\\ude00\\n/",true,false,null],"b":{},"c":[],"a":{"__proto__":1}} ';
  assert.deepEqual(parse(same), JSON.parse(same));
  assert.ok(Object.hasOwn(parse('{"__proto__":{"t":1}}') as object, '__proto__'));
  for (const whole of ['1.0', '1e0', '1E+2', '-0', '0.0', '-0.0']) {
    const n = parse(whole);
    assert.ok(n instanceof Number && !Number.isInteger(n) && intIn(n, 0, 100) === null, whole);
    assert.equal(Number(n), Number(whole));
  }
  assert.equal(stringify(parse('{"x":[1.0,1e0,1,1.5,-3.0,1e16]}')), '{"x":[1.0,1.0,1,1.5,-3.0,1e16]}');
  assert.equal(JSON.stringify(parse('[1.0]')), '[1]');
  assert.equal(intIn(parse('1'), 0, 1), 1);
  assert.equal(timeOf(parse('9007199254740991')), TIME_MOST);
  assert.equal(timeOf(parse('9007199254740992')), null);
  for (const bad of [
    '', ' ', '{', '[1,]', '{"a":1,}', '{a:1}', "'a'", '01', '1.', '.5', '+1', '-', '1e', '1e999', 'NaN', 'Infinity', 'nul', '1 2', '[1 2]',
    '"a', '"\t"', '"\\x"', '"\\u12"', '"\\ud800"', '"\\udc00x"', '{"a" 1}', '\ufeff1', '\u00a01', '/**/1',
  ])
    assert.throws(() => parse(bad), SyntaxError, JSON.stringify(bad));
  assert.ok(parse('['.repeat(64) + ']'.repeat(64)));
  assert.throws(() => parse('['.repeat(65) + ']'.repeat(65)), SyntaxError);
  assert.throws(() => parse('['.repeat(100_000)), SyntaxError);
});

test('white space, names cut by characters, and format characters', () => {
  assert.equal(trim('\u0085 a \u3000'), 'a');
  assert.equal(trim('\ufeff'), '\ufeff');
  assert.equal(trim(' \n '), '');
  assert.equal(cut(` ${'😀'.repeat(65)}`, 64), '😀'.repeat(64));
  assert.ok(isFormat('\u202e') && isFormat('\ufeff') && isFormat('\u{e0020}') && !isFormat('a') && !isFormat(''));
  // Half a character can't be said; a packet with one is read by nobody.
  assert.equal(stringify('a\ud83d'), '"a\ufffd"');
});

test('a card\'s data is measured as it was written, and handed on in plain numbers', () => {
  const card = (d: string) => embedOf(parse(`{"ti":"T","d":${d}}`))!.data;
  assert.deepEqual(card('{"price":64200.0,"n":[1.0]}'), { price: 64200, n: [1] });
  assert.equal(typeof card('{"price":64200.0}')!.price, 'number');
  assert.equal(card('1.0'), null);
});

test('the host keeps its port where it is not the scheme\'s own', () => {
  assert.equal(hostOf('wss://Satellite.IM/hub'), 'satellite.im');
  assert.equal(hostOf('wss://satellite.im:443/hub'), 'satellite.im');
  assert.equal(hostOf('ws://h:443/hub'), 'h:443');
  assert.equal(hostOf('wss://h:80/hub'), 'h:80');
  assert.equal(hostOf('ws://127.0.0.1:8787/hub'), '127.0.0.1:8787');
  assert.throws(() => hostOf(`wss://${'a.'.repeat(140)}/hub`));
});

test('plain ws is for this machine', async () => {
  for (const u of ['ws://localhost:1/', 'ws://dev.localhost/', 'ws://localhost./', 'ws://127.3.2.1/', 'ws://[::1]/']) assert.ok(isLocal(u), u);
  for (const u of ['ws://relay.example/', 'ws://notlocalhost/', 'ws://127.0.0.1.example/', 'ws://128.0.0.1/']) assert.ok(!isLocal(u), u);
  await assert.rejects(Hub.connect('ws://relay.example/hub', Keys.generate(), 't'), /ws:\/\//);
});

/** A hub that says `hello` and takes any sign-in, keeping what it was sent in `sent`. */
function hubSaying(hello: Record<string, unknown>, sent: string[] = []): WebSocketLike {
  return class {
    onmessage: ((e: { data: string }) => void) | null = null;
    constructor() {
      setTimeout(() => this.onmessage?.({ data: JSON.stringify(hello) }), 0);
    }
    send(data: string) {
      sent.push(data);
      setTimeout(() => this.onmessage?.({ data: '{"ok":true}' }), 0);
    }
    close() {}
  } as unknown as WebSocketLike;
}

test('a hub with only the v1 sign-in, or a short number, is refused', async () => {
  const keys = Keys.generate();
  const sent: string[] = [];
  const hello = '07'.repeat(32);
  const connect = (say: Record<string, unknown>, options = {}) =>
    Hub.connect('wss://relay.example/hub', keys, 't', { WebSocket: hubSaying(say, sent), ...options });
  await assert.rejects(connect({ hello }), /v1 sign-in/);
  await assert.rejects(connect({ hello: '07'.repeat(15), v2: true }), /too short/);
  await assert.rejects(connect({ hello: '07'.repeat(15) }, { allowV1: true }), /too short/);
  assert.deepEqual(sent, [], 'and nothing signed for it');
  assert.equal((await connect({ hello }, { allowV1: true })).info.v2, false);
  assert.equal((await connect({ hello, v2: true })).info.v2, true);
  assert.equal(JSON.parse(sent[1]!).host, 'relay.example');
  const plain = { WebSocket: hubSaying({ hello, v2: true }), allowInsecure: true };
  assert.equal((await Hub.connect('ws://relay.example/hub', keys, 't', plain)).info.v2, true);
});

test('a message nests no deeper than a history can carry', () => {
  assert.equal(depth(1), 0);
  assert.equal(depth(parse('{"a":[1.0,{"b":{}}],"c":[]}')), 4);
  const deep = (n: number) => messageOf(parse(`{"id":"a1","x":"x","at":1,"new":${'['.repeat(n)}${']'.repeat(n)}}`), 'w');
  assert.ok(deep(47));
  assert.equal(deep(48), null);
});

test('a history says the words as last edited, in `w` too where a message holds more than words', async () => {
  const space = Space.create('Edits');
  const keys = Keys.generate();
  const writer = 'ab'.repeat(16);
  const asker = 'cd'.repeat(16);
  // A hub with nobody on it: what it says is said here, and what it is told is kept.
  let hear: (e: HubEvent) => void = () => {};
  const told: Record<string, any>[] = [];
  const keep = (sealed: Uint8Array) => void told.push(JSON.parse(new TextDecoder().decode(open(space.key, sealed)!)));
  const hub = {
    id: keys.id, keys, closed: false,
    on: (fn: typeof hear) => ((hear = fn), () => {}),
    join: async () => [],
    sendRoom: (_room: string, p: Uint8Array) => keep(p),
    sendRoomTo: (_room: string, _to: string, p: Uint8Array) => keep(p),
  };
  await SpaceChat.open(hub as unknown as Hub, space, 'Answers');
  const say = (from: string, what: object) =>
    hear({ type: 'roomPacket', room: space.chatRoom, from, payload: seal(space.key, stringify(what)) });
  const more = { plain: {}, file: { a: [{}], w: 'old' }, sticker: { st: {}, w: 'old' }, poll: { pl: {}, w: 'old' }, card: { em: [{ ti: 'T' }], w: 'old' } };
  for (const [id, has] of Object.entries(more)) {
    say(writer, { t: 'msg', id, x: 'old', at: 5, n: 'W', ...has });
    say(writer, { t: 'edit', id, x: 'new', ed: 9 });
  }
  say(asker, { t: 'sync?', since: 0, v: 0 });
  const history = told.find((t) => t.t === 'hist')!.m as Record<string, unknown>[];
  assert.equal(history.length, 5);
  for (const j of history) {
    const m = messageOf(j, writer)!;
    // A sticker's and a poll's words aren't edited, as in the app.
    const fixed = j.id === 'sticker' || j.id === 'poll';
    assert.deepEqual([m.text, m.edited], fixed ? ['old', null] : ['new', 9], String(j.id));
    assert.equal('w' in j, j.id !== 'plain');
  }
});

test('of deletions waiting for a roster, the sender with the most loses their oldest', () => {
  const r = new Refused();
  r.add('mod', 'mod', 'real', false);
  // A few senders, each under as many keys as they like.
  for (let i = 0; i < REFUSED_MOST * 2; i++) r.add('xyz'[i % 3]!, `key${i}`, 'post', false);
  r.add('mod', 'mod', 'real', true);
  r.add('mod', 'mod', 'real', false);
  assert.equal(r.size, REFUSED_MOST);
  const all: string[] = [];
  r.judge((by, id, signed) => (all.push(`${by} ${id} ${signed}`), true));
  assert.equal(all.length, REFUSED_MOST);
  assert.deepEqual(all.filter((x) => x.startsWith('mod')), ['mod real true'], 'said again, kept once, as signed');
  assert.ok(all.includes(`key${REFUSED_MOST * 2 - 1} post false`) && !all.includes('key0 post false'));
  assert.equal(r.size, 0);
});
