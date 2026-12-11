// The strict JSON reader: what it takes, what it refuses, and which numbers are integers. Run it in JavaScript too
// (`dart test -p node test/json_test.dart`): there `1.0 is int`, which is what the reader is for.
import 'dart:convert';

import 'package:test/test.dart';
import 'package:uplink_sdk/uplink_sdk.dart';

void main() {
  test('reads what dart:convert reads', () {
    for (final t in [
      'null',
      ' true ',
      '[]',
      '{ }',
      '[1, -2 ,3]',
      '{"a":{"b":[false,null,"x"]},"a b":0}',
      r'"\"\\\/\b\f\n\r\tAé😀"',
      '"é ✓ 😀  \u007f"',
      '{"a":1,"b":2,"a":3}',
      '1.5',
      '-0.25e2',
      '-0.0',
      '9007199254740991',
    ]) {
      expect(jsonEncode(readJson(t)), jsonEncode(jsonDecode(t)), reason: t);
    }
  });

  test('refuses what is not JSON', () {
    for (final t in [
      '',
      ' ',
      '01',
      '-',
      '+1',
      '1.',
      '.5',
      '1e',
      '1e+',
      '0x10',
      'NaN',
      'Infinity',
      '-Infinity',
      'tru',
      'nul',
      'True',
      '[1,]',
      '[,1]',
      '[1 2]',
      '[1',
      '{"a":1,}',
      '{"a" 1}',
      '{a:1}',
      "{'a':1}",
      '{"a":1',
      '{1:1}',
      '"a',
      '"a\nb"',
      '"\u0000"',
      r'"\x41"',
      r'"\u12g4"',
      r'"\u12',
      r'"\',
      r'"\ud800"',
      r'"\ud800A"',
      r'"\udc00"',
      '"${String.fromCharCode(0xD800)}"',
      '1 2',
      '{} x',
      '﻿{}',
      ' 1',
      '/* */1',
      '1e999',
    ]) {
      expect(() => readJson(t), throwsFormatException, reason: t);
    }
  });

  test('64 deep and no deeper', () {
    expect(readJson('[' * 64 + ']' * 64), isA<List<Object?>>());
    expect(() => readJson('[' * 65 + ']' * 65), throwsFormatException);
    expect(readJson('${'{"a":' * 64}1${'}' * 64}'), isA<Map<String, Object?>>());
    expect(() => readJson('${'{"a":' * 65}1${'}' * 65}'), throwsFormatException);
    expect(() => readJson('[' * 100000), throwsFormatException);
  });

  test('a number is an integer only where it is written as one', () {
    for (final t in ['0', '1', '-1', '2147483647', '9007199254740991']) {
      expect(readJson(t), isA<int>(), reason: t);
    }
    for (final t in ['1.0', '1e0', '1E0', '10e-1', '0.0', '-0.0', '-0', '-1.0', '1.765e12', '1.5']) {
      expect(readJson(t), isNot(isA<int>()), reason: t);
    }
    Object? n(String t) => readJson(t);
    expect(intIn(n('1'), 0, versionMost), 1);
    expect(intIn(n('1.0'), 0, versionMost), isNull);
    expect(intIn(n('1e0'), 0, versionMost), isNull);
    expect(intIn(n('-1'), 0, versionMost), isNull);
    expect(intIn(n('2147483648'), 0, versionMost), isNull);
    expect(intIn('1', 0, 2), isNull);
    expect(intIn(null, 0, 2), isNull);
    expect(timeOf(n('9007199254740991')), timeMost);
    for (final t in ['9007199254740992', '9007199254740993', '9223372036854775808', '1${'0' * 40}', '1765000000000.0']) {
      expect(timeOf(n(t)), isNull, reason: t);
    }
  });

  test('an app is handed plain numbers', () {
    final card = Embed.fromJson(readJson('{"ti":"x","d":{"a":1.0,"b":[2.0,0.5],"c":3}}'))!;
    expect(card.data, {'a': 1.0, 'b': [2.0, 0.5], 'c': 3});
    expect(card.data!['a'], isA<num>());
    final m = Message.fromJson(readJson('{"id":"a","x":"y","at":1,"zz":1.0}') as Map<String, Object?>, 'f')!;
    expect(m.raw['zz'], isA<num>());
    expect(Message.fromJson(readJson('{"id":"a","x":"y","at":1.0}') as Map<String, Object?>, 'f'), isNull);
  });
}
