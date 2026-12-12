/// The automod's two signed pieces (`automod/README.md`, "On the wire"; `js/src/automod_signed.ts`), kept beside the
/// roster as a space's description is, never in it: an older build rebuilds a roster's signed bytes from the fields it
/// knows, so a new field there would have it refuse every roster.
///
/// - [SpaceAutomod]: the space's rules, numbered, signed by its owner or an admin.
/// - [AutomodApproval]: a moderator letting one held message through, signed, so anyone catching a newcomer up can
///   pass it on (the hub keeps only a room's newest packets).
///
/// The bytes signed are written as the roster's are: a prefix, then the JSON with its keys in the order given.
library;

import 'dart:convert';
import 'dart:typed_data';

import 'automod.dart';
import 'crypto.dart';
import 'roster.dart';
import 'text.dart';

final _hexKey = RegExp(r'^[0-9a-f]{66}$');
final _hexSig = RegExp(r'^[0-9a-f]{128}$');

bool _signedBy(String keyHex, String by, List<int> bytes, String sigHex) {
  try {
    final k = fromHex(keyHex);
    return idOf(k) == by && verify(k, bytes, fromHex(sigHex));
  } catch (_) {
    return false;
  }
}

/// A space's automod rules as its owner or an admin set them. On the wire: `{t: automod, a: {r, v, by, k, s}}`.
class SpaceAutomod {
  const SpaceAutomod(this.rules, this.version, this.by, this.byKey, this.sig);

  final AutomodRules rules;

  /// The newest version wins; at the same version, the signature that sorts last.
  final int version;

  /// The signer's name, and their public key (66 hex digits).
  final String by;
  final String byKey;

  /// 128 hex digits.
  final String sig;

  /// `ghost-hangout automod|` and `{c, r, v, by, k}`: naming the room, so rules can't be carried to another space.
  static Uint8List signedBytes(String room, AutomodRules rules, int version, String by, String byKey) =>
      utf8Bytes('ghost-hangout automod|${jsonEncode({'c': room, 'r': rules.toJson(), 'v': version, 'by': by, 'k': byKey})}');

  /// [rules] signed by [keys] at [version]. The rules are signed as every reader will read them back
  /// ([AutomodRules.fromJson]: words trimmed and cut), so the signature checks out on every device.
  static SpaceAutomod sign(String room, AutomodRules rules, int version, Keys keys) {
    final read = AutomodRules.fromJson(rules.toJson());
    final sig = keys.sign(signedBytes(room, read, version, keys.id, keys.publicHex));
    return SpaceAutomod(read, version, keys.id, keys.publicHex, toHex(sig));
  }

  Map<String, Object?> toJson() => {'r': rules.toJson(), 'v': version, 'by': by, 'k': byKey, 's': sig};

  /// From the wire; null where a field is missing or the version is below 1. Not yet checked: [trustedFor].
  static SpaceAutomod? fromJson(Object? j) {
    if (j is! Map) return null;
    final r = j['r'], v = j['v'], by = j['by'], k = j['k'], s = j['s'];
    if (intIn(v, 1, timeMost) == null || v is! int || by is! String || k is! String || !_hexKey.hasMatch(k)) return null;
    if (s is! String || !_hexSig.hasMatch(s)) return null;
    // An array is an object to JavaScript, whose rules it reads as the default's.
    if (r is! Map && r is! List) return null;
    return SpaceAutomod(AutomodRules.fromJson(r), v, by, k, s);
  }

  /// Signed by the key it names, for the space whose chat room is [room]; whether that key may set them is
  /// [trustedFor]'s question.
  bool signedIn(String room) => _signedBy(byKey, by, signedBytes(room, rules, version, by, byKey), sig);

  /// Signed by the key it names, that key the space owner's or an admin's ([Roster.canManage]).
  bool trustedFor(String room, Roster roster) => signedIn(room) && roster.canManage(by);

  /// Whether these rules replace [other]: a higher version, or at the same version the signature that sorts last.
  bool newerThan(SpaceAutomod? other) =>
      other == null || version > other.version || (version == other.version && sig.compareTo(other.sig) > 0);

  @override
  String toString() => 'SpaceAutomod(v$version by $by: $rules)';
}

/// A moderator letting a held message through, as it stood at [edited] (0: never edited). `{m, e, by, k, s}`.
class AutomodApproval {
  const AutomodApproval(this.id, this.edited, this.by, this.byKey, this.sig);

  /// The message's id.
  final String id;

  /// When the message was last edited as it was let through; 0: never. An edit after it is looked at again.
  final int edited;
  final String by;
  final String byKey;
  final String sig;

  /// `ghost-hangout automod ok|` and `{c, m, e, by, k}`.
  static Uint8List signedBytes(String room, String id, int edited, String by, String byKey) =>
      utf8Bytes('ghost-hangout automod ok|${jsonEncode({'c': room, 'm': id, 'e': edited, 'by': by, 'k': byKey})}');

  static AutomodApproval sign(String room, String id, int edited, Keys keys) {
    final sig = keys.sign(signedBytes(room, id, edited, keys.id, keys.publicHex));
    return AutomodApproval(id, edited, keys.id, keys.publicHex, toHex(sig));
  }

  Map<String, Object?> toJson() => {'m': id, 'e': edited, 'by': by, 'k': byKey, 's': sig};

  /// From the wire; null where a field is missing. Not yet checked: [signedIn], [countsFor].
  static AutomodApproval? fromJson(Object? j) {
    if (j is! Map) return null;
    final m = j['m'], e = j['e'], by = j['by'], k = j['k'], s = j['s'];
    // 64 UTF-16 code units at most, as JavaScript counts a string's length.
    if (m is! String || m.isEmpty || m.runes.length > 64 || timeOf(e) == null || e is! int) return null;
    if (by is! String || k is! String || !_hexKey.hasMatch(k) || s is! String || !_hexSig.hasMatch(s)) return null;
    return AutomodApproval(m, e, by, k, s);
  }

  /// Signed by the key it names, in the space whose chat room is [room].
  bool signedIn(String room) => _signedBy(byKey, by, signedBytes(room, id, edited, by, byKey), sig);

  /// Whether its signer may let [writer]'s messages through: the owner, or one who manages messages above them.
  bool countsFor(String writer, Roster roster) =>
      roster.isOwner(by) || (roster.can(by, Perm.manageMessages) && roster.outranks(by, writer));

  @override
  String toString() => 'AutomodApproval($id at $edited by $by)';
}
