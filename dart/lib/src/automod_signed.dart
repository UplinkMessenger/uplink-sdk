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
final _hexHash = RegExp(r'^[0-9a-f]{64}$');
final _hexSig = RegExp(r'^[0-9a-f]{128}$');

bool _signedBy(String keyHex, String by, List<int> bytes, String sigHex) {
  try {
    final k = fromHex(keyHex);
    return idOf(k) == by && verify(k, bytes, fromHex(sigHex));
  } catch (_) {
    return false;
  }
}

/// A space's automod rules as its owner or an admin set them. On the wire: `{t: automod, a: {r, v, by, k, s}}`, and with
/// an epoch `e` and the owner's signature of it `es`. Only the owner starts an epoch, and rules of a later one win
/// whatever the versions, so no admin's version can keep the owner from setting them.
class SpaceAutomod {
  const SpaceAutomod(this.rules, this.version, this.by, this.byKey, this.sig, [this.epoch = 0, this.epochSig]);

  final AutomodRules rules;

  /// The newest version of an epoch wins; at the same version, the signature that sorts last.
  final int version;

  /// The signer's name, and their public key (66 hex digits).
  final String by;
  final String byKey;

  /// 128 hex digits.
  final String sig;

  /// 0: none yet, the rules an admin set before the owner ever did.
  final int epoch;

  /// The owner's signature over the epoch (128 hex), where the epoch is above 0.
  final String? epochSig;

  /// `ghost-hangout automod|` and `{c, r, v, by, k}`, then `e` and `es` where there is an epoch: naming the room, so
  /// rules can't be carried to another space.
  static Uint8List signedBytes(
    String room,
    AutomodRules rules,
    int version,
    String by,
    String byKey, [
    int epoch = 0,
    String? epochSig,
  ]) => utf8Bytes(
    'ghost-hangout automod|${jsonEncode({
      'c': room,
      'r': rules.toJson(),
      'v': version,
      'by': by,
      'k': byKey,
      if (epoch > 0) ...{'e': epoch, 'es': epochSig},
    })}',
  );

  /// The message an owner (their key, hex) signs to start [epoch] of the rules of the space whose chat room is [room].
  static Uint8List epochMessage(String owner, String room, int epoch) =>
      utf8Bytes('ghost-hangout automod epoch|$owner|$room|$epoch');

  /// [rules] signed by [keys] at [version]. The rules are signed as every reader will read them back
  /// ([AutomodRules.fromJson]: words trimmed and cut), so the signature checks out on every device.
  static SpaceAutomod sign(String room, AutomodRules rules, int version, Keys keys, [int epoch = 0, String? epochSig]) {
    final read = AutomodRules.fromJson(rules.toJson());
    final sig = keys.sign(signedBytes(room, read, version, keys.id, keys.publicHex, epoch, epochSig));
    return SpaceAutomod(read, version, keys.id, keys.publicHex, toHex(sig), epoch, epochSig);
  }

  /// The rules to follow [before] (null: none): the owner starts a new epoch, numbered by the clock ([now], in
  /// milliseconds) so that it is later than any they began and no longer hold; an admin goes on in the one held. Null
  /// where an admin would have to go past the highest version: only the owner can set them then.
  static SpaceAutomod? next(
    String room,
    AutomodRules rules,
    SpaceAutomod? before, {
    required bool owner,
    required Keys keys,
    required int now,
  }) {
    if (owner) {
      final after = (before?.epoch ?? 0) + 1, epoch = now > after ? now : after;
      return sign(room, rules, 1, keys, epoch, toHex(keys.sign(epochMessage(keys.publicHex, room, epoch))));
    }
    final version = before?.version ?? 0;
    if (version >= timeMost) return null;
    return sign(room, rules, version + 1, keys, before?.epoch ?? 0, before?.epochSig);
  }

  Map<String, Object?> toJson() => {
    'r': rules.toJson(),
    'v': version,
    'by': by,
    'k': byKey,
    's': sig,
    if (epoch > 0) ...{'e': epoch, 'es': epochSig},
  };

  /// From the wire; null where a field is missing or the version is below 1. Not yet checked: [trustedFor].
  static SpaceAutomod? fromJson(Object? j) {
    if (j is! Map) return null;
    final r = j['r'], v = j['v'], by = j['by'], k = j['k'], s = j['s'];
    if (intIn(v, 1, timeMost) == null || v is! int || by is! String || k is! String || !_hexKey.hasMatch(k)) return null;
    if (s is! String || !_hexSig.hasMatch(s)) return null;
    // An array is an object to JavaScript, whose rules it reads as the default's.
    if (r is! Map && r is! List) return null;
    // An epoch is above 0 and signed, or not there at all.
    final e = j['e'], es = j['es'];
    if (e == null && es == null && !j.containsKey('e') && !j.containsKey('es')) {
      return SpaceAutomod(AutomodRules.fromJson(r), v, by, k, s);
    }
    if (intIn(e, 1, timeMost) == null || e is! int || es is! String || !_hexSig.hasMatch(es)) return null;
    return SpaceAutomod(AutomodRules.fromJson(r), v, by, k, s, e, es);
  }

  /// Signed by the key it names, for the space whose chat room is [room], its epoch by the owner of [roster]; whether
  /// the signer may set them is [trustedFor]'s question.
  bool signedIn(String room, Roster roster) {
    if (!_signedBy(byKey, by, signedBytes(room, rules, version, by, byKey, epoch, epochSig), sig)) return false;
    final es = epochSig;
    if (es == null) return epoch == 0;
    try {
      return epoch > 0 && verify(fromHex(roster.owner), epochMessage(roster.owner, room, epoch), fromHex(es));
    } catch (_) {
      return false;
    }
  }

  /// Signed rightly ([signedIn]), by the space's owner or an admin ([Roster.canManage]).
  bool trustedFor(String room, Roster roster) => signedIn(room, roster) && roster.canManage(by);

  /// Whether these rules replace [other]: a later epoch, then a higher version, then the signature that sorts last.
  bool newerThan(SpaceAutomod? other) {
    if (other == null) return true;
    if (epoch != other.epoch) return epoch > other.epoch;
    return version > other.version || (version == other.version && sig.compareTo(other.sig) > 0);
  }

  @override
  String toString() => 'SpaceAutomod(v$version by $by: $rules)';
}

/// What an approval holds of a message's words (`automodText` in `chat.dart`): their SHA-256, in hex.
String automodWords(String text) => toHex(sha256(utf8Bytes(text)));

/// A moderator letting a held message through, as it stood at [edited] (0: never edited), with the words it had then:
/// other words under the same id and time are not let through. `{m, e, by, k, h, s}`.
class AutomodApproval {
  const AutomodApproval(this.id, this.edited, this.by, this.byKey, this.words, this.sig);

  /// The message's id.
  final String id;

  /// When the message was last edited as it was let through; 0: never. An edit after it is looked at again.
  final int edited;
  final String by;
  final String byKey;

  /// The SHA-256 of what the automod read of it ([automodWords]), 64 hex.
  final String words;
  final String sig;

  /// `ghost-hangout automod ok|` and `{c, m, e, by, k, h}`.
  static Uint8List signedBytes(String room, String id, int edited, String by, String byKey, String words) => utf8Bytes(
    'ghost-hangout automod ok|${jsonEncode({'c': room, 'm': id, 'e': edited, 'by': by, 'k': byKey, 'h': words})}',
  );

  /// [text] is what the automod read of the message: `automodText` of it.
  static AutomodApproval sign(String room, String id, int edited, String text, Keys keys) {
    final words = automodWords(text);
    final sig = keys.sign(signedBytes(room, id, edited, keys.id, keys.publicHex, words));
    return AutomodApproval(id, edited, keys.id, keys.publicHex, words, toHex(sig));
  }

  Map<String, Object?> toJson() => {'m': id, 'e': edited, 'by': by, 'k': byKey, 'h': words, 's': sig};

  /// From the wire; null where a field is missing. Not yet checked: [signedIn], [countsFor].
  static AutomodApproval? fromJson(Object? j) {
    if (j is! Map) return null;
    final m = j['m'], e = j['e'], by = j['by'], k = j['k'], s = j['s'];
    // 64 characters (code points) at most, as every library counts them.
    if (m is! String || m.isEmpty || m.runes.length > 64 || timeOf(e) == null || e is! int) return null;
    if (by is! String || k is! String || !_hexKey.hasMatch(k) || s is! String || !_hexSig.hasMatch(s)) return null;
    final h = j['h'];
    if (h is! String || !_hexHash.hasMatch(h)) return null;
    return AutomodApproval(m, e, by, k, h, s);
  }

  /// Signed by the key it names, in the space whose chat room is [room].
  bool signedIn(String room) => _signedBy(byKey, by, signedBytes(room, id, edited, by, byKey, words), sig);

  /// Whether it is of a message that says [text] (what the automod reads of it) and was last edited at [edited].
  bool covers(int edited, String text) => this.edited >= edited && words == automodWords(text);

  /// Whether its signer may let [writer]'s messages through: the owner, or one who manages messages above them.
  bool countsFor(String writer, Roster roster) =>
      roster.isOwner(by) || (roster.can(by, Perm.manageMessages) && roster.outranks(by, writer));

  @override
  String toString() => 'AutomodApproval($id at $edited by $by)';
}
