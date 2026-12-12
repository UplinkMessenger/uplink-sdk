// Every library refuses what is in ../vectors/refuse.json: keys, points, signatures and sealed packets that are not
// what they should be. One wrong answer here is two libraries reading one input two ways.
@TestOn('vm')
library;

import 'dart:convert';
import 'dart:io';

import 'package:test/test.dart';
import 'package:uplink_sdk/uplink_sdk.dart';

void main() {
  final v = jsonDecode(File('../vectors/refuse.json').readAsStringSync()) as Map<String, Object?>;
  List<Map<String, Object?>> cases(String set) => (v[set] as List).cast<Map<String, Object?>>();
  String s(Map<String, Object?> c, String key) => c[key] as String;

  test('what must be refused is', () {
    final mine = Keys.fromHex(v['scalar'] as String);
    for (final c in cases('hex_scalar')) {
      expect(() => Keys.fromHex(s(c, 'in')), throwsA(anything), reason: 'hex_scalar ${c['what']}');
    }
    for (final c in cases('scalar_bytes')) {
      expect(() => Keys.fromScalar(fromHex(s(c, 'hex'))), throwsA(anything), reason: 'scalar_bytes ${c['what']}');
    }
    for (final c in cases('agree')) {
      expect(() => mine.agree(fromHex(s(c, 'pub'))), throwsA(anything), reason: 'agree ${c['what']}');
    }
    for (final c in cases('verify')) {
      expect(verify(fromHex(s(c, 'key')), fromHex(s(c, 'msg')), fromHex(s(c, 'sig'))), isFalse, reason: 'verify ${c['what']}');
    }
    for (final c in cases('signed')) {
      expect(openSigned(s(c, 'clear'), s(c, 'kind'), v['signed_room'] as String), isNull, reason: 'signed ${c['what']}');
    }
    for (final c in cases('role_reads')) {
      expect(Role.fromJson(readJson(s(c, 'json'))) != null, c['reads'], reason: 'role ${c['what']}');
    }
    for (final c in cases('open')) {
      expect(open(fromHex(s(c, 'key')), fromHex(s(c, 'sealed'))), isNull, reason: 'open ${c['what']}');
    }
  });

  test("an admin taken away doesn't come back", () {
    final o = v['roster_order'] as Map<String, Object?>;
    final owner = o['owner'] as String, room = o['room'] as String;
    Roster roster(Object? text) => Roster.fromJson(readJson(text as String))!;
    final believed = o['believed'] as Map<String, Object?>;
    believed.forEach((name, t) => expect(roster(t).trustedIn(owner, room), isTrue, reason: name));
    (o['not_believed'] as Map<String, Object?>)
        .forEach((name, t) => expect(roster(t).trustedIn(owner, room), isFalse, reason: name));
    for (final c in (o['takes'] as List).cast<Map<String, Object?>>()) {
      expect(roster(believed[c['next']]).replaces(roster(believed[c['held']])), c['takes'], reason: '$c');
    }
  });
}
