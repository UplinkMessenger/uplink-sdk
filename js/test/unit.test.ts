import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Keys, ReadOnlyRoom, Role, Roster, Space, open, randomBytes, seal, verify } from '../src/index.ts';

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
