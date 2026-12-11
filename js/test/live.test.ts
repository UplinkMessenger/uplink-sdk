// Against a real relay: `UPLINK_TEST_HUB=ws://127.0.0.1:8787/hub npm test`. Skipped without it.
// A relay of your own for it: `dart run bin/relay.dart --port 8787` in github.com/UplinkMessenger/uplink-relay.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { type ChatEvent, Hub, Keys, Roster, Space, SpaceChat, seal } from '../src/index.ts';

const url = process.env.UPLINK_TEST_HUB;
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const said = (text: string) => (e: ChatEvent) => (e.type === 'message' && e.message.text === text ? true : undefined);

test('two installs talk in a space; a latecomer catches up; a ban holds', { skip: !url }, async () => {
  const owner = Keys.generate();
  const space = Space.create('Global chat', owner);

  const a = await Hub.connect(url!, owner, 'sdk-test');
  const chatA = await SpaceChat.open(a, space, 'Platform');
  const b = await Hub.connect(url!, Keys.generate(), 'sdk-test');
  const chatB = await SpaceChat.open(b, Space.fromLink(space.link), 'Guest');

  const heardA = chatB.next(said('hello from the platform'));
  await chatA.send('hello from the platform');
  assert.ok(await heardA, 'b heard a');
  const heardB = chatA.next(said('hello back'));
  await chatB.send('hello back');
  assert.ok(await heardB, 'a heard b');

  // b takes a name: a is told, and b's messages carry it.
  const renamed = chatA.next((e) => (e.type === 'hello' && e.person.id === b.id && e.person.name === 'Guest Two' ? true : undefined));
  chatB.rename(' Guest Two ');
  assert.ok(await renamed, 'a heard the new name');
  assert.equal(chatB.name, 'Guest Two');
  const named = chatA.next((e) => (e.type === 'message' && e.message.text === 'named now' ? e.message.name : undefined));
  await chatB.send('named now');
  assert.equal(await named, 'Guest Two');

  // Someone who comes later is handed what the hub kept.
  const c = await Hub.connect(url!, Keys.generate(), 'sdk-test');
  const chatC = await SpaceChat.open(c, space, 'Late');
  await sleep(1500);
  const texts = chatC.messages.map((m) => m.text);
  assert.ok(texts.includes('hello from the platform') && texts.includes('hello back'), `c caught up: ${texts}`);

  // The owner bans b: everyone stops hearing b.
  chatA.ban(b.id);
  await sleep(800);
  assert.ok(chatC.roster.banned.has(b.id), 'c took the owner\'s roster');
  const heardBanned = chatC.next(said('am I still here?'), 2000).then(() => true, () => false);
  await chatB.send('am I still here?').catch(() => {});
  assert.equal(await heardBanned, false, 'nobody hears a banned install');

  for (const h of [a, b, c]) h.close();
});

test('a roster held from before is believed where the owner signed it; a close says its code', { skip: !url, timeout: 30_000 }, async () => {
  const owner = Keys.generate();
  const space = Space.create('Held roster', owner);
  const guest = Keys.generate();
  // Signed by the owner and kept by a page, say, but no longer among the room's newest packets (here: never said).
  const next = Roster.first(space.owner, space.kind).next();
  next.banned.add(guest.id);
  const held = next.signedBy(owner);
  const hubs: Hub[] = [];
  const hub = async (keys: Keys, device = 'sdk-test') => {
    const h = await Hub.connect(url!, keys, device);
    hubs.push(h);
    return h;
  };
  try {
    const chatB = await SpaceChat.open(await hub(Keys.generate()), space, 'Guest', { roster: held });
    assert.equal(chatB.roster.version, held.version);
    assert.ok(chatB.roster.banned.has(guest.id));
    // One the owner didn't sign is not believed.
    const forged = held.clone();
    forged.sig = null;
    const chatC = await SpaceChat.open(await hub(Keys.generate()), space, 'Guest', { roster: forged });
    assert.equal(chatC.roster.version, 0);

    // The same name and device again takes the first one's place: it is told 4409. Closing one's own says no code.
    const d1 = await hub(guest, 'same device');
    const replaced = new Promise<number | null>((ok) => d1.on((e) => void (e.type === 'closed' && ok(e.code))));
    const d2 = await hub(guest, 'same device');
    assert.equal(await replaced, 4409);
    const mine = new Promise<number | null>((ok) => d2.on((e) => void (e.type === 'closed' && ok(e.code))));
    d2.close();
    assert.equal(await mine, null);
  } finally {
    for (const h of hubs) h.close();
  }
});

test('a history is held to the roster as live messages are', { skip: !url }, async () => {
  const owner = Keys.generate();
  const space = Space.create('Held to the roster', owner);
  const a = await Hub.connect(url!, owner, 'sdk-test');
  const chatA = await SpaceChat.open(a, space, 'Owner');
  const bannedId = Keys.generate().id;
  chatA.ban(bannedId);

  // Someone answering a newcomer's catching up names a banned writer beside an ordinary one.
  const f = await Hub.connect(url!, Keys.generate(), 'sdk-test');
  await SpaceChat.open(f, space, 'Forger');
  const b = await Hub.connect(url!, Keys.generate(), 'sdk-test');
  const chatB = await SpaceChat.open(b, space, 'Newcomer');
  await sleep(1000);
  assert.ok(chatB.roster.banned.has(bannedId), 'b took the owner\'s roster');
  const member = chatB.next(said('from a member'));
  f.sendRoomTo(space.chatRoom, b.id, seal(space.key, JSON.stringify({ t: 'hist', to: b.id, m: [
    { id: 'aaaaaaaaaaaaaaaa', x: 'from the banned', at: 1, n: 'Banned', f: bannedId },
    { id: 'bbbbbbbbbbbbbbbb', x: 'from a member', at: 2, n: 'Member', f: '0123456789abcdef0123456789abcdef' },
  ] })));
  assert.ok(await member, 'b took the member\'s words');
  assert.ok(!chatB.messages.some((m) => m.text === 'from the banned'), 'b took a banned writer\'s words from a history');
  for (const h of [a, f, b]) h.close();
});
