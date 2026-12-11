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
    for (final c in cases('open')) {
      expect(open(fromHex(s(c, 'key')), fromHex(s(c, 'sealed'))), isNull, reason: 'open ${c['what']}');
    }
  });
}
