// The automod answers ../vectors/automod.json as every Uplink library must (js/test/automod.test.ts).
import 'dart:convert';
import 'dart:io';

import 'package:test/test.dart';
import 'package:uplink_sdk/uplink_sdk.dart';

void main() {
  final v = jsonDecode(File('../vectors/automod.json').readAsStringSync()) as Map<String, Object?>;

  test('messages', () {
    for (final c in (v['messages'] as List).cast<Map<String, Object?>>()) {
      final got = automodCheck(c['text'] as String, AutomodRules.fromJson(c['rules'] ?? const {}));
      final categories = {for (final r in got.reasons) r.category}.toList()..sort();
      expect(
        {'action': got.action.name, 'severity': got.severity, 'categories': categories},
        {'action': c['action'], 'severity': c['severity'], 'categories': c['categories']},
        reason: jsonEncode(c['text']),
      );
    }
  });

  test('names', () {
    for (final c in (v['names'] as List).cast<Map<String, Object?>>()) {
      final got = automodCheckName(c['name'] as String, AutomodRules.fromJson(c['rules'] ?? const {}));
      expect(got.ok, c['ok'], reason: jsonEncode(c['name']));
      if (c['ok'] != true) expect(got.category, c['category'], reason: jsonEncode(c['name']));
    }
  });

  test('rules on the wire: what is missing or not understood is the default', () {
    expect(AutomodRules.fromJson(null), AutomodRules.defaults);
    expect(AutomodRules.fromJson({'l': 'loud', 'n': 'yes', 'ai': 'all'}), AutomodRules.defaults);
    final r = AutomodRules.fromJson({
      'l': 'strict',
      'b': [' a ', 7, '', 'b'],
      'h': ['c'],
      'n': false,
      'ai': 'act',
    });
    expect(r, const AutomodRules(level: AutomodLevel.strict, block: ['a', 'b'], hold: ['c'], names: false, ai: AutomodAi.act));
    expect(AutomodRules.fromJson(r.toJson()), r);
    expect(jsonEncode(r.toJson()), '{"l":"strict","b":["a","b"],"h":["c"],"n":false,"ai":"act"}');
    expect(AutomodRules.fromJson({'b': [for (var i = 0; i < 300; i++) 'w$i']}).block.length, automodWordsMost);
    // Cut to 64 code points, not UTF-16 code units: an emoji is one.
    final long = AutomodRules.fromJson({'b': ['😀' * 70]}).block.single;
    expect(long.runes.length, automodWordLength);
    expect(r.copyWith(level: AutomodLevel.off).level, AutomodLevel.off);
  });

  test('a reason hides the middle of the word found; the worst first, then in the order found', () {
    expect(automodCheck('n1gg3r').reasons[0].match, 'n****r');
    final v = automodCheck('this fucking shit, you idiot');
    // idiot (1, one more for "you") comes before fuck and shit in the lexicon: all three 2, so it stays first.
    expect([for (final r in v.reasons) '${r.category} ${r.severity} ${r.match}'], [
      'harassment 2 i***t',
      'profanity 2 f**k',
      'profanity 2 s**t',
    ]);
  });

  test('a name not fit to show', () {
    expect(automodStandIn('0123456789abcdef'), 'Member 0123');
    expect(automodCheckName('xX_n1gger_Xx').match, 'n****r');
  });

  test('the signed rules and approval, byte for byte', () {
    final core = jsonDecode(File('../vectors/core.json').readAsStringSync()) as Map<String, Object?>;
    final s = v['signed'] as Map<String, Object?>;
    final keys = Keys.fromHex(((core['keys'] as List)[s['key'] as int] as Map)['scalar'] as String);
    final room = s['room'] as String;
    final rules = s['rules'] as Map<String, Object?>;
    final a = SpaceAutomod.fromJson(rules['packet'])!;
    expect(utf8.decode(SpaceAutomod.signedBytes(room, a.rules, a.version, a.by, a.byKey)), rules['bytes']);
    final roster = Roster.first(keys.publicHex, SpaceKind.text);
    expect(a.trustedFor(room, roster), isTrue);
    expect(a.trustedFor('another-room', roster), isFalse);
    expect(a.trustedFor(room, Roster.first(Keys.generate().publicHex, SpaceKind.text)), isFalse,
        reason: 'signed by one who may not manage the space');
    expect(jsonDecode(jsonEncode(a.toJson())), rules['packet']);
    // RFC 6979: signing again gives the same signature.
    expect(SpaceAutomod.sign(room, a.rules, a.version, keys).toJson(), a.toJson());

    final approval = s['approval'] as Map<String, Object?>;
    final ok = AutomodApproval.fromJson(approval['packet'])!;
    expect(utf8.decode(AutomodApproval.signedBytes(room, ok.id, ok.edited, ok.by, ok.byKey)), approval['bytes']);
    expect(ok.signedIn(room), isTrue);
    expect(ok.signedIn('another-room'), isFalse);
    expect(jsonDecode(jsonEncode(ok.toJson())), approval['packet']);
    expect(AutomodApproval.sign(room, ok.id, ok.edited, keys).toJson(), ok.toJson());

    final kinds = s['kinds'] as Map<String, Object?>;
    final k = SpaceAutomod.fromJson(kinds['packet'])!;
    expect(utf8.decode(SpaceAutomod.signedBytes(room, k.rules, k.version, k.by, k.byKey)), kinds['bytes']);
    expect(k.trustedFor(room, roster), isTrue);
    expect(k.rules.kinds, {'threat': AutomodAction.block, 'harassment': AutomodAction.allow, 'profanity': AutomodAction.hold});
    expect(jsonDecode(jsonEncode(k.toJson())), kinds['packet']);
    expect(SpaceAutomod.sign(room, k.rules, k.version, keys).toJson(), k.toJson());
  });

  test('a kind set on its own: only the kinds, only the actions; none set is none sent', () {
    final r = AutomodRules.fromJson({
      'cat': {'slur': 'hold', 'custom': 'block', 'spam': 'loud'},
    });
    expect(r.kinds, {'slur': AutomodAction.hold});
    expect(AutomodRules.defaults.toJson().containsKey('cat'), isFalse);
    expect(AutomodRules.fromJson(r.toJson()), r);
    expect(r.withKind('profanity', AutomodAction.block).withKind('slur', null).kinds, {'profanity': AutomodAction.block});
    expect(jsonEncode(r.withKind('threat', AutomodAction.block).toJson()), endsWith('"cat":{"slur":"hold","threat":"block"}}'));
  });
}
