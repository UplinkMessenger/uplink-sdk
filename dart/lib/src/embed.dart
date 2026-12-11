/// Embeds (`core/src/embed.rs`): cards in a message, made by an app built on Uplink. A trade, an order, a match, a
/// listing: a title, a few words, facts in a row, a link and buttons, and the app's own data, which its own screens
/// read to open the thing the card is about. A message carries them in `em`, a list of at most [Embed.most].
///
/// Every library and the app read a card the same way, held by `vectors/core.json`:
///
/// - `k`, its kind: the app's own word for what it is, `[a-z0-9][a-z0-9_.-]{0,31}`; anything else reads as `card`.
/// - `ti` title (120 characters at most), `ds` words (1000), `ft` a footer (120): trimmed, cut where longer.
/// - `u`, the link the card opens, and an action's `u`: `https://` only, 1024 characters at most, no white space, control
///   or format characters, and no `@` in its host; anything else is left off. Nothing in a card can start another
///   program on the reader's device.
/// - `c`, an accent colour, `#rrggbb` (written in small letters).
/// - `fl`, facts: the first 8 with words in `v` (200), each with a name `n` (40).
/// - `ac`, buttons: the first 3 with a label `l` (40) and a link `u` or an id `id` (`[A-Za-z0-9_.:-]{1,64}`) for the
///   app to act on.
/// - `d`, the app's own data: a JSON object of 2048 bytes at most, written compactly.
/// - A card with no title, words, facts or link is left off.
///
/// A message with cards says its words in `w`, and in `x` a line for each card and then the words: what a reader that
/// doesn't know cards (an older build of the app) shows.
library;

import 'dart:convert';

import 'json.dart';
import 'text.dart';

/// A fact on a card: "Entry", "64,200".
class EmbedField {
  const EmbedField(this.name, this.value);
  final String name;
  final String value;
}

/// A button on a card: its label, and the link it opens or the id the app acts on (or both).
class EmbedAction {
  const EmbedAction(this.label, {this.link, this.id});
  final String label;
  final String? link;
  final String? id;
}

/// A card in a message (the library's comment has the rules).
class Embed {
  const Embed(
    this.kind, {
    this.title = '',
    this.description = '',
    this.link,
    this.color,
    this.fields = const [],
    this.actions = const [],
    this.footer = '',
    this.data,
  });

  /// The app's word for what it is: `trade`.
  final String kind;
  final String title;
  final String description;

  /// What the card opens: `https://` only.
  final String? link;

  /// An accent colour, `#rrggbb`.
  final String? color;
  final List<EmbedField> fields;
  final List<EmbedAction> actions;
  final String footer;

  /// The app's own data: what its screens need to open the thing (`{'trade': '123'}`).
  final Map<String, Object?>? data;

  static const most = 4;
  static const titleMost = 120, descriptionMost = 1000, footerMost = 120;
  static const fieldNameMost = 40, fieldValueMost = 200, labelMost = 40, linkMost = 1024;
  static const fieldsMost = 8, actionsMost = 3, dataMost = 2048;

  static final _kind = RegExp(r'^[a-z0-9][a-z0-9_.-]{0,31}$');
  static final _actionId = RegExp(r'^[A-Za-z0-9_.:-]{1,64}$');
  static final _color = RegExp(r'^#[0-9a-fA-F]{6}$');
  static final _hostEnd = RegExp('[/?#]');

  static String _text(Object? j, String key, int most) {
    final v = j is Map ? j[key] : null;
    return v is String ? cutText(v, most) : '';
  }

  /// [s] where it may be a card's link: `https://` and something after, short enough, no white space, control or format
  /// characters, a host with no `@` in it (`https://bank.example@evil.example/` opens evil.example), and no `\`. The
  /// host is there: a browser skips more slashes, so `https:///bank.example@evil.example/` opens evil.example too.
  static String? linkOf(Object? s) {
    if (s is! String) return null;
    final t = trimText(s);
    final host = t.length > 8 ? t.substring(8).split(_hostEnd).first : '';
    final ok = host.isNotEmpty &&
        !host.contains('@') &&
        !t.contains(r'\') &&
        t.substring(0, 8).toLowerCase() == 'https://' &&
        t.runes.length <= linkMost &&
        !t.runes.any((c) => isWhiteSpace(c) || isControl(c) || isFormat(c));
    return ok ? t : null;
  }

  static String? _colorOf(Object? s) => s is String && _color.hasMatch(s) ? s.toLowerCase() : null;

  static Map<String, Object?>? _dataOf(Object? v) =>
      v is Map<String, Object?> && utf8.encode(jsonEncode(v)).length <= dataMost
          ? plainJson(v) as Map<String, Object?>
          : null;

  /// A card from what came, as much of it as a card may hold; null where it is not one.
  static Embed? fromJson(Object? j) {
    if (j is! Map) return null;
    final fields = <EmbedField>[];
    final fl = j['fl'];
    for (final f in fl is List ? fl : const []) {
      if (fields.length >= fieldsMost) break;
      final value = _text(f, 'v', fieldValueMost);
      if (value.isNotEmpty) fields.add(EmbedField(_text(f, 'n', fieldNameMost), value));
    }
    final actions = <EmbedAction>[];
    final ac = j['ac'];
    for (final a in ac is List ? ac : const []) {
      if (actions.length >= actionsMost) break;
      if (a is! Map) continue;
      final label = _text(a, 'l', labelMost);
      final link = linkOf(a['u']);
      final id = a['id'] is String && _actionId.hasMatch(a['id'] as String) ? a['id'] as String : null;
      if (label.isNotEmpty && (link != null || id != null)) actions.add(EmbedAction(label, link: link, id: id));
    }
    final k = j['k'];
    final e = Embed(
      k is String && _kind.hasMatch(k) ? k : 'card',
      title: _text(j, 'ti', titleMost),
      description: _text(j, 'ds', descriptionMost),
      link: linkOf(j['u']),
      color: _colorOf(j['c']),
      fields: fields,
      actions: actions,
      footer: _text(j, 'ft', footerMost),
      data: _dataOf(j['d']),
    );
    return e.title.isNotEmpty || e.description.isNotEmpty || e.fields.isNotEmpty || e.link != null ? e : null;
  }

  /// The cards in a message's `em`: the first [most] that read as cards.
  static List<Embed> listFromJson(Object? em) => [
        for (final j in em is List ? em : const []) fromJson(j),
      ].whereType<Embed>().take(most).toList();

  /// The card as said in a message.
  Map<String, Object?> toJson() => {
        'k': kind,
        if (title.isNotEmpty) 'ti': title,
        if (description.isNotEmpty) 'ds': description,
        if (link != null) 'u': link,
        if (color != null) 'c': color,
        if (fields.isNotEmpty) 'fl': [for (final f in fields) {'n': f.name, 'v': f.value}],
        if (actions.isNotEmpty)
          'ac': [
            for (final a in actions) {'l': a.label, if (a.link != null) 'u': a.link, if (a.id != null) 'id': a.id},
          ],
        if (footer.isNotEmpty) 'ft': footer,
        if (data != null) 'd': data,
      };

  /// Throws where this card can't be sent as it is: what a reader would leave off is refused here instead, so a writer
  /// learns of it. Long words are cut, as a message's are.
  void check() {
    if (!_kind.hasMatch(kind)) throw ArgumentError("an embed's kind is a short lowercase word ([a-z0-9_.-], 32 at most), not \"$kind\"");
    if (link != null && linkOf(link) == null) throw ArgumentError("an embed's link is https:// only, 1024 characters at most: $link");
    if (color != null && _colorOf(color) == null) throw ArgumentError("an embed's colour is #rrggbb, not $color");
    if (fields.length > fieldsMost) throw ArgumentError('an embed has $fieldsMost fields at most');
    if (fields.any((f) => trimText(f.value).isEmpty)) throw ArgumentError("an embed's field needs a value");
    if (actions.length > actionsMost) throw ArgumentError('an embed has $actionsMost actions at most');
    for (final a in actions) {
      if (trimText(a.label).isEmpty) throw ArgumentError("an embed's action needs a label");
      if (a.link == null && a.id == null) throw ArgumentError("an embed's action needs a link or an id");
      if (a.link != null && linkOf(a.link) == null) throw ArgumentError("an embed action's link is https:// only, 1024 characters at most");
      if (a.id != null && !_actionId.hasMatch(a.id!)) throw ArgumentError("an embed action's id is [A-Za-z0-9_.:-], 64 at most");
    }
    if (data != null && _dataOf(data) == null) throw ArgumentError("an embed's data is a JSON object of $dataMost bytes at most");
    if (trimText(title).isEmpty && trimText(description).isEmpty && fields.isEmpty && link == null) {
      throw ArgumentError('an embed needs a title, a description, a field or a link');
    }
  }

  /// The card's line for a reader that doesn't know cards: its title (or kind), and its link.
  String get line {
    final head = title.isEmpty ? kind : title;
    return link == null ? head : '$head · $link';
  }

  /// A message's `x` where it has cards: a line for each, then its words.
  static String fallback(String text, List<Embed> embeds) => [for (final e in embeds) e.line, if (text.isNotEmpty) text].join('\n');
}
