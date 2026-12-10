import 'dart:convert';

import 'package:test/test.dart';
import 'package:uplink_sdk/uplink_sdk.dart';

void main() {
  test('seals and opens', () {
    final key = randomBytes(32);
    final sealed = seal(key, 'hello');
    expect(utf8.decode(open(key, sealed)!), 'hello');
    expect(open(randomBytes(32), sealed), isNull);
  });

  test('signs and verifies', () {
    final k = Keys.generate();
    final sig = k.sign('words');
    expect(verify(k.public, 'words', sig), isTrue);
    expect(verify(k.public, 'other', sig), isFalse);
    expect(k.id.length, 32);
    expect(Keys.fromHex(k.scalarHex).publicHex, k.publicHex);
    expect(() => Keys.fromHex('zz'), throwsArgumentError);
  });

  test('a link comes back as the space', () {
    final k = Keys.generate();
    final s = Space.create('Global chat ✓', k);
    expect(Space.fromLink(s.link), s);
    final v = Space.create('x').withKind(SpaceKind.voice).onRelay('relay.example.com');
    expect(Space.fromLink(v.link), v);
    expect(s.ownerId, k.id);
  });

  test('the owner signs and is believed; a stranger is not', () {
    final owner = Keys.generate();
    final r = Roster.first(owner.publicHex, SpaceKind.text);
    final n = r.next()..banned.add('00' * 16);
    final s = n.signedBy(owner);
    expect(s.trustedFor(owner.publicHex), isTrue);
    expect(s.can('00' * 16, Perm.chat), isFalse);
    expect(Roster.fromJson(jsonDecode(jsonEncode(s.toJson())))!.trustedFor(owner.publicHex), isTrue);
    expect(r.next().signedBy(Keys.generate()).trustedFor(owner.publicHex), isFalse);
  });

  test("admins need the owner's grant", () {
    final owner = Keys.generate();
    final admin = Keys.generate();
    final n = Roster.first(owner.publicHex, SpaceKind.text).next()..grantAdmin(owner, admin.id);
    final s = n.signedBy(owner);
    expect(s.trustedFor(owner.publicHex), isTrue);
    expect(s.canManage(admin.id), isTrue);
    expect(s.roleOf(admin.id).id, Role.admin);
    final forged = Roster.first(owner.publicHex, SpaceKind.text).next()..assigned[admin.id] = Role.admin;
    expect(forged.signedBy(owner).trustedFor(owner.publicHex), isFalse);
  });

  test("a read-only room's grants are signed", () {
    final owner = Keys.generate();
    final ro = Space.create('News', owner).readOnlyRoom()!;
    ro.grant(owner, 'ab' * 16);
    expect(ro.grantsVersion, 1);
    expect(ro.grantsSig, isNotNull);
    expect(() => ro.grant(Keys.generate(), 'cd' * 16), throwsStateError);
    expect(Space.create('No owner').readOnlyRoom(), isNull);
  });
}
