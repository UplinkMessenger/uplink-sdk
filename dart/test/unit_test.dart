import 'dart:convert';

import 'package:test/test.dart';
import 'package:uplink_sdk/src/refused.dart';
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

  final feed = 'ab' * 16;
  Roster firstIn(Keys owner, [String? room]) => Roster.firstIn(owner.publicHex, SpaceKind.text, room ?? feed);

  test('form 2 is good in its own space alone', () {
    final owner = Keys.generate();
    final s = firstIn(owner).nextBy(owner.id).signedBy(owner);
    expect((s.epoch, s.version), (1, 1));
    expect(s.trustedIn(owner.publicHex, feed), isTrue);
    expect(s.trustedIn(owner.publicHex, 'cd' * 16), isFalse);
    expect(s.trustedFor(owner.publicHex), isFalse);
    expect(Roster.fromJson(readJson(jsonEncode(s.toJson())))!.trustedIn(owner.publicHex, feed), isTrue);
    expect(utf8.decode(s.signedBytes()), startsWith('ghost-hangout roster v2|'));
  });

  test('a grant in form 2 names its space', () {
    final owner = Keys.generate(), admin = Keys.generate();
    final lobby = (firstIn(owner, 'cd' * 16).nextBy(owner.id)..grantAdmin(owner, admin.id)).signedBy(owner);
    expect(lobby.canManage(admin.id), isTrue);
    // The lobby's grant carried into a roster the admin signs for the feed is not believed there.
    final carried = firstIn(owner).next()
      ..assigned[admin.id] = Role.admin
      ..adminGrants[admin.id] = lobby.adminGrants[admin.id]!
      ..version = 1000;
    expect(carried.signedBy(admin).trustedIn(owner.publicHex, feed), isFalse);
  });

  test('the owner always wins', () {
    final owner = Keys.generate(), admin = Keys.generate();
    final r = (firstIn(owner).nextBy(owner.id)..grantAdmin(owner, admin.id)).signedBy(owner);
    // An admin jumps to the ceiling: believed, and nothing an admin signs can follow it.
    final frozen = (r.nextBy(admin.id)..version = versionMost).signedBy(admin);
    expect(frozen.trustedIn(owner.publicHex, feed) && frozen.newerThan(r), isTrue);
    expect(() => frozen.nextBy(admin.id), throwsA(isA<NotAllowed>()));
    expect(frozen.next().version, versionMost);
    // The owner's next starts a new epoch, which replaces it; the admin's frozen roster said again does not.
    final back = frozen.nextBy(owner.id).signedBy(owner);
    expect((back.epoch, back.version), (2, 1));
    expect(back.trustedIn(owner.publicHex, feed) && back.newerThan(frozen), isTrue);
    expect(frozen.newerThan(back), isFalse);
    // An admin can't start an epoch of their own.
    final own = back.nextBy(admin.id)..epoch = 3;
    expect(own.signedBy(admin).trustedIn(owner.publicHex, feed), isFalse);
  });

  test('form 1 never replaces a signed form 2', () {
    final owner = Keys.generate();
    final two = firstIn(owner).nextBy(owner.id).signedBy(owner);
    final one = (Roster.first(owner.publicHex, SpaceKind.text).next()..version = 50).signedBy(owner);
    expect(one.trustedIn(owner.publicHex, feed), isTrue);
    expect(one.newerThan(two), isFalse);
    // Over an unsigned first roster of form 2 (a space's start), the app's form 1 is taken.
    expect(one.newerThan(firstIn(owner)), isTrue);
  });

  test('a roster is read strictly', () {
    final owner = Keys.generate();
    final good = jsonEncode(firstIn(owner).nextBy(owner.id).signedBy(owner).toJson());
    Roster? bent(void Function(Map<String, Object?> j) f) {
      final j = readJson(good) as Map<String, Object?>;
      f(j);
      return Roster.fromJson(j);
    }

    expect(bent((_) {}), isNotNull);
    expect(bent((j) => j['v'] = readJson('1.0')), isNull);
    expect(bent((j) => j['v'] = versionMost + 1), isNull);
    expect(bent((j) => j['e'] = -1), isNull);
    expect(bent((j) => j['e'] = 0), isNull, reason: 'an epoch signature with no epoch');
    expect(bent((j) => ((j['roles'] as List)[0] as Map)['r'] = 10.5), isNull);
    expect(bent((j) => (j['roles'] as List).add('not a role')), isNull);
    expect(bent((j) => j['b'] = ['Not an id']), isNull);
    expect(bent((j) => j['a'] = {'ab' * 16: 1}), isNull);
    expect(bent((j) => j['n'] = null), isNull);
    expect(bent((j) => j['sv'] = 3), isNull);
    expect(bent((j) => j.remove('sv')), isNull);
  });

  test('what is too big to hand on is left out of a history', () {
    final fields = {'id': 'a1', 'x': '"' * 20000, 'at': 1, 'n': 'N'};
    final packet = signPacket(Keys.generate(), 'ab' * 16, 'msg', fields);
    expect(packet.length, lessThan(messageMost), reason: 'it was said all the same');
    final m = Message.fromJson(fields, 'w')!
      ..signed = true
      ..packet = packet;
    expect(m.stored(), isEmpty);
    m.packet = 'P';
    expect(m.stored(), hasLength(1));
    final unsigned = Message.fromJson({...fields, 'new': 'x' * 64000}, 'w')!;
    expect(unsigned.stored(), isEmpty);
  });

  test('a message nests no deeper than a history can carry', () {
    expect(depthOf(1), 0);
    expect(depthOf({'a': [1, {'b': <String, Object?>{}}], 'c': <Object?>[]}), 4);
    Message? said(int n) => Message.fromJson(
        readJson('{"id":"a1","x":"x","at":1,"new":${'[' * n}1${']' * n}}') as Map<String, Object?>, 'w');
    expect(said(47), isNotNull);
    expect(said(48), isNull);
  });

  test('a history says the words as last edited, a caption under a file too', () {
    final m = Message.fromJson({'t': 'msg', 'id': 'a1', 'x': 'first', 'at': 1, 'n': 'N'}, 'w')!
      ..text = 'second'
      ..edited = 5;
    final back = Message.fromJson(m.stored().single, 'w')!;
    expect((back.text, back.edited), ('second', 5));
    m
      ..signed = true
      ..packet = 'P'
      ..editPacket = 'E';
    final list = m.stored();
    expect([for (final j in list) j['p']], ['P', 'E']);
    expect((list[0]['x'], list[0].containsKey('t')), ('second', false));
    for (final extra in ['a', 'st', 'pl']) {
      final j = {'id': 'a2', 'x': 'a file\nold', 'w': 'old', 'at': 1, 'n': 'N', extra: <Object?>[]};
      final file = Message.fromJson(j, 'w')!;
      expect(file.stored().single['x'], 'a file\nold', reason: 'not edited: as it came');
      file
        ..text = 'new'
        ..edited = 5;
      expect(Message.fromJson(file.stored().single, 'w')!.text, 'new', reason: extra);
    }
  });

  test('white space, format characters and cuts', () {
    expect(trimText('\u0085 a \u3000'), 'a');
    expect(trimText('\ufeff'), '\ufeff');
    expect(trimText(' \n\t'), '');
    expect(isFormat(0x202E) && isFormat(0xFEFF) && isFormat(0xE0020) && !isFormat(0x61), isTrue);
    expect(cutText(' 😀😀😀 ', 2), '😀😀');
    expect(cutText('a\ud800b', 9), 'a\ufffdb');
  });

  test('the host keeps its port where it is not the scheme\'s own', () {
    expect(hostOf('wss://Satellite.IM/hub'), 'satellite.im');
    expect(hostOf('wss://satellite.im:443/hub'), 'satellite.im');
    expect(hostOf('ws://h:80/hub'), 'h');
    expect(hostOf('ws://h:443/hub'), 'h:443');
    expect(hostOf('wss://h:80/hub'), 'h:80');
    expect(hostOf('ws://127.0.0.1:8787/hub'), '127.0.0.1:8787');
    expect(hostOf('ws://[::1]:8787/hub'), '[::1]:8787');
    expect(() => hostOf('wss://${'a.' * 140}/hub'), throwsA(isA<HubException>()));
  });

  test('plain ws:// is for this machine', () async {
    Future<String> why(String url) => Hub.connect(url, Keys.generate(), 't', timeout: const Duration(seconds: 3))
        .then((_) => 'connected', onError: (Object e) => '$e');
    for (final url in ['ws://relay.example/hub', 'ws://localhost.example/hub', 'ws://128.0.0.1/hub', 'ws://[::2]/hub']) {
      expect(await why(url), contains('ws:// (no TLS)'), reason: url);
    }
    for (final url in ['ws://localhost:1/', 'ws://dev.localhost:1/', 'ws://127.3.2.1:1/', 'ws://[::1]:1/']) {
      expect(await why(url), isNot(contains('ws:// (no TLS)')), reason: url);
    }
    expect(await why('http://relay.example/hub'), contains('wss://'));
  });

  test('of deletions waiting for a roster, the sender with the most loses their oldest', () {
    final r = Refused()..add('mod', 'mod', 'real', false);
    // A few senders, each under as many keys as they like.
    for (var i = 0; i < refusedMost * 2; i++) {
      r.add('xyz'[i % 3], 'key$i', 'post', false);
    }
    r
      ..add('mod', 'mod', 'real', true)
      ..add('mod', 'mod', 'real', false);
    expect(r.length, refusedMost);
    final all = <String>[];
    r.judge((by, id, signed) {
      all.add('$by $id $signed');
      return true;
    });
    expect(all, hasLength(refusedMost));
    expect(all.where((x) => x.startsWith('mod')), ['mod real true'], reason: 'said again, kept once, as signed');
    expect(all, contains('key${refusedMost * 2 - 1} post false'));
    expect(all, isNot(contains('key0 post false')));
    expect(r.length, 0);
  });
}
