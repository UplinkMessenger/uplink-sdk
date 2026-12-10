// Every library reproduces ../vectors/core.json, written by the Rust core and checked against the app's own code.
import 'dart:convert';
import 'dart:io';

import 'package:test/test.dart';
import 'package:uplink_sdk/uplink_sdk.dart';

void main() {
  final v = jsonDecode(File('../vectors/core.json').readAsStringSync()) as Map<String, Object?>;
  final keys = [for (final k in v['keys'] as List) Keys.fromHex((k as Map)['scalar'] as String)];

  test('keys and names', () {
    for (final (i, k) in (v['keys'] as List).indexed) {
      expect(keys[i].publicHex, (k as Map)['public']);
      expect(keys[i].id, k['id']);
    }
  });

  test('the conversation key, from both ends', () {
    expect(toHex(conversationKey(keys[0], keys[1].public)), v['conversation_key']);
    expect(toHex(conversationKey(keys[1], keys[0].public)), v['conversation_key']);
  });

  test('derived keys', () {
    for (final d in (v['derive'] as List).cast<Map<String, Object?>>()) {
      expect(toHex(derive(fromHex(d['key'] as String), d['label'] as String)), d['out']);
    }
  });

  test('signatures: the same bytes, and the vector verifies', () {
    final s = v['signature'] as Map<String, Object?>;
    final k = keys.firstWhere((k) => k.publicHex == s['key']);
    expect(toHex(k.sign(fromHex(s['message'] as String))), s['sig']);
    expect(verify(fromHex(s['key'] as String), fromHex(s['message'] as String), fromHex(s['sig'] as String)), isTrue);
    expect(verify(fromHex(s['key'] as String), 'another message', fromHex(s['sig'] as String)), isFalse);
  });

  test('signing in to the hub', () {
    final s = v['sign_in'] as Map<String, Object?>;
    final n = fromHex(s['nonce'] as String);
    expect(toHex(signInMessage(n)), s['v1_message']);
    expect(toHex(signInMessage(n, s['v2_host'] as String)), s['v2_message']);
  });

  test('a space and its link', () {
    final s = v['space'] as Map<String, Object?>;
    final space = Space(
      seed: s['seed'] as String,
      name: s['name'] as String,
      owner: s['owner'] as String,
      kind: SpaceKind.of(s['kind'] as String),
    );
    expect(space.link, s['link']);
    expect(space.room, s['room']);
    expect(space.token, s['token']);
    expect(toHex(space.key), s['key']);
    expect(space.chatRoom, s['chat_room']);
    expect(space.chatToken, s['chat_token']);
    final ro = space.readOnlyRoom()!;
    expect(ro.room, s['read_only_room']);
    expect(ro.base, s['read_only_base']);
    expect(Space.fromLink(s['link'] as String), space);
    expect(Space.fromLink((s['link'] as String).split('#')[1]), space);
    final away = space.onRelay('Relay.Example.com');
    expect(Space.fromLink(away.link), away);
    expect(away.relay, 'relay.example.com');
    expect(() => Space.fromLink('https://satellite.im/join/#nope'), throwsFormatException);
  });

  test('sealing', () {
    final s = v['seal'] as Map<String, Object?>;
    final key = fromHex(s['key'] as String);
    final sealed = sealWithNonce(key, fromHex(s['nonce'] as String), s['clear'] as String);
    expect(toHex(sealed), s['sealed']);
    expect(utf8.decode(open(key, sealed)!), s['clear']);
    final bent = sealed.sublist(0)..[20] ^= 1;
    expect(open(key, bent), isNull);
  });

  test('a signed roster: read, believed, and written back to the same bytes', () {
    final r = v['roster'] as Map<String, Object?>;
    final roster = Roster.fromJson(r['json'])!;
    expect(utf8.decode(roster.signedBytes()), r['signed']);
    expect(roster.trustedFor(r['owner'] as String), isTrue);
    expect(jsonDecode(jsonEncode(roster.toJson())), r['json']);
    final again = Roster.fromJson(r['json'])!..sig = null;
    expect(again.signedBy(keys[0]).sig, (r['json'] as Map)['s'], reason: 'RFC 6979: the same signature');
  });

  test('the comment permission: who writes where, and which messages are taken', () {
    final c = v['comment'] as Map<String, Object?>;
    final roster = Roster.fromJson(c['json'])!;
    expect(utf8.decode(roster.signedBytes()), c['signed']);
    expect(roster.trustedFor(c['owner'] as String), isTrue);
    expect(jsonDecode(jsonEncode(roster.toJson())), c['json']);
    for (final x in (c['can'] as List).cast<Map<String, Object?>>()) {
      expect(roster.can(x['id'] as String, Perm.chat), x['chat'], reason: 'chat ${x['id']}');
      expect(roster.can(x['id'] as String, Perm.comment), x['comment'], reason: 'comment ${x['id']}');
    }
    for (final x in (c['messages'] as List).cast<Map<String, Object?>>()) {
      final m = Message.fromJson(x['json'] as Map<String, Object?>, x['from'] as String)!;
      expect(roster.can(m.from, Perm.toWrite(inThread: m.thread != null)), x['taken'], reason: '${m.id} from ${m.from}');
    }
    for (final kind in SpaceKind.values) {
      expect(Role.defaultsFor(kind).every((r) => !r.perms.contains(Perm.comment)), isTrue, reason: "a new space's roles don't name it");
    }
  });

  test('embeds: cards read as the core reads them', () {
    final e = v['embeds'] as Map<String, Object?>;
    for (final c in e['cases'] as List) {
      final read = [for (final x in Embed.listFromJson((c as Map)['em'])) x.toJson()];
      expect(jsonEncode(read), jsonEncode(c['read']));
    }
  });

  test('embeds: messages with cards, read and written', () {
    final e = v['embeds'] as Map<String, Object?>;
    for (final c in e['messages'] as List) {
      final j = ((c as Map)['json'] as Map).cast<String, Object?>();
      final m = Message.fromJson(j, 'someone')!;
      expect(m.text, c['text']);
      expect(jsonEncode([for (final x in m.embeds) x.toJson()]), jsonEncode(j['em']));
      expect(jsonEncode(m.toJson()), jsonEncode(j));
    }
  });

  test('embeds: what a reader would leave off is refused', () {
    const Embed('trade', title: 'BTC long', link: 'https://x.example/t/1', fields: [EmbedField('Entry', '1')], actions: [EmbedAction('Open', id: 'open')]).check();
    for (final bad in [
      const Embed('Trade', title: 'x'),
      const Embed('trade'),
      const Embed('trade', title: 'x', link: 'http://x.example'),
      const Embed('trade', title: 'x', link: 'tradeapp://t/1'),
      const Embed('trade', title: 'x', color: 'green'),
      const Embed('trade', title: 'x', actions: [EmbedAction('Open')]),
      Embed('trade', title: 'x', data: {'a': 'x' * 2048}),
    ]) {
      expect(bad.check, throwsArgumentError);
    }
  });
}
