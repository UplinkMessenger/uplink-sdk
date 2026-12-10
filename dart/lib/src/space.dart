/// A space: 32 random bytes, its seed, and everything made from it (`lib/voice/voice.dart`, `VoiceChannel`). The
/// room's name on the hub, the token that lets one in and the key everything in it is sealed with are each derived from
/// the seed under a label of its own, so whoever holds a space's link holds all three and the relay holds none.
library;

import 'dart:convert';
import 'dart:typed_data';

import 'crypto.dart';

/// What a space is for.
enum SpaceKind {
  /// Chat and voice.
  voice,

  /// A chat.
  text,

  /// Files with a chat.
  files,

  /// A call you walk around in.
  open;

  /// A kind from its word; voice for anything else, as the app reads it.
  static SpaceKind of(String wire) => values.firstWhere((k) => k.name == wire, orElse: () => voice);
}

/// Where links are opened: Uplink's site.
const site = 'https://satellite.im';

/// Base64url without padding.
String base64UrlNoPad(List<int> b) => base64Url.encode(b).replaceAll('=', '');

/// Bytes from base64url without padding; null where it isn't.
Uint8List? fromBase64UrlNoPad(String s) {
  if (!RegExp(r'^[A-Za-z0-9_-]*$').hasMatch(s) || s.length % 4 == 1) return null;
  try {
    return base64Url.decode(s + '=' * ((4 - s.length % 4) % 4));
  } catch (_) {
    return null;
  }
}

final _link =
    RegExp(r'^([0-9a-f]{64})(?:\.([A-Za-z0-9_-]*))?(?:\.(0[23][0-9a-f]{64}))?(?:\.(voice|text|files|open))?$');

/// A space.
class Space {
  /// A space from its parts. [seed] is 64 lowercase hex digits.
  Space({required this.seed, required this.name, this.owner = '', this.kind = SpaceKind.voice, this.relay}) {
    if (!RegExp(r'^[0-9a-f]{64}$').hasMatch(seed)) throw ArgumentError('a seed is 64 lowercase hex digits');
  }

  /// A new space called [name], owned by [owner] where one is given (a platform's key, say: its owner decides who may
  /// write, moderate and ban). A texting space, as a platform's chat is.
  factory Space.create(String name, [Keys? owner]) =>
      Space(seed: toHex(randomBytes(32)), name: name, owner: owner?.publicHex ?? '', kind: SpaceKind.text);

  /// The space a link is (or just the part after its `#`). Throws [FormatException] where it isn't one.
  factory Space.fromLink(String link) {
    String? relay;
    final at = link.lastIndexOf('@');
    final hashAt = link.indexOf('#');
    if (at >= 0 && (hashAt < 0 || at > hashAt)) {
      relay = link.substring(at + 1).toLowerCase();
      link = link.substring(0, at);
    }
    final h = link.indexOf('#');
    final m = _link.firstMatch(h >= 0 ? link.substring(h + 1) : link);
    if (m == null) throw const FormatException('not a space link');
    var name = 'Space';
    final raw = m[2] == null ? null : fromBase64UrlNoPad(m[2]!);
    if (raw != null) {
      try {
        final n = utf8.decode(raw);
        if (n.isNotEmpty) name = n;
      } on FormatException {
        // not UTF-8: the app's default name
      }
    }
    return Space(seed: m[1]!, name: name, owner: m[3] ?? '', kind: SpaceKind.of(m[4] ?? 'voice'), relay: relay);
  }

  /// 32 bytes as 64 lowercase hex digits: everything else comes from it.
  final String seed;

  /// What it is called.
  final String name;

  /// The public key (33 bytes as hex) of whoever made it: its owner, whose signed roster decides its roles. Empty for
  /// a space with no owner, where everyone is a member.
  final String owner;

  /// What it is for.
  final SpaceKind kind;

  /// The relay it lives on, where its link names one (`…@relay.example.com`); null for Uplink's own.
  final String? relay;

  /// The same space with another kind.
  Space withKind(SpaceKind kind) => Space(seed: seed, name: name, owner: owner, kind: kind, relay: relay);

  /// The same space on another relay (its host, as a link names it).
  Space onRelay(String host) => Space(seed: seed, name: name, owner: owner, kind: kind, relay: host.toLowerCase());

  String _hexOf(String label, [int first = 32]) => toHex(derive(fromHex(seed), label).sublist(0, first));

  /// The call's room on the hub (16 bytes as hex).
  String get room => _hexOf('voice room', 16);

  /// The call room's token (32 bytes as hex).
  String get token => _hexOf('voice token');

  /// The key everything said in the space is sealed with (32 bytes).
  Uint8List get key => derive(fromHex(seed), 'voice key');

  /// The space's chat room: a room of its own beside the call's, which anyone looking at the space is in.
  String get chatRoom => _hexOf('hangout room', 16);

  /// The chat room's token.
  String get chatToken => _hexOf('hangout token');

  /// The owner's name on the hub, where the space has an owner.
  String? get ownerId {
    if (owner.isEmpty) return null;
    try {
      return idOf(fromHex(owner));
    } on FormatException {
      return null;
    }
  }

  /// A link anyone can open to join: in a browser at satellite.im/join, or in the app. The seed is after the `#`,
  /// which a browser never sends to a server.
  String get link {
    final out = StringBuffer('$site/join/#$seed.${base64UrlNoPad(utf8.encode(name))}');
    if (owner.isNotEmpty) out.write('.$owner');
    if (kind != SpaceKind.voice) out.write('.${kind.name}');
    if (relay != null) out.write('@$relay');
    return out.toString();
  }

  /// The space's room on the relay where only its owner and the admins the owner named may post: the relay itself
  /// keeps everyone else from writing. Its name is bound to the owner's key, so nobody else can open it first.
  ReadOnlyRoom? readOnlyRoom() {
    Uint8List o;
    try {
      o = fromHex(owner);
    } on FormatException {
      return null;
    }
    if (o.length != 33) return null;
    final base = derive(fromHex(seed), 'read-only room').sublist(0, 16);
    final room = toHex(sha256([...utf8.encode('ghost-ro|'), ...base, ...o]).sublist(0, 16));
    return ReadOnlyRoom(room: room, base: toHex(base), owner: owner);
  }

  @override
  bool operator ==(Object other) =>
      other is Space &&
      other.seed == seed &&
      other.name == name &&
      other.owner == owner &&
      other.kind == kind &&
      other.relay == relay;

  @override
  int get hashCode => Object.hash(seed, name, owner, kind, relay);

  @override
  String toString() => 'Space($name, ${kind.name})';
}

/// A read-only room ([Space.readOnlyRoom]).
class ReadOnlyRoom {
  ReadOnlyRoom({required this.room, required this.base, required this.owner});

  final String room;
  final String base;
  final String owner;
  int grantsVersion = 0;

  /// Admin id → the owner's signature (128 hex) over `ghost-circle admin|<owner hex>|<id>`, sorted by id.
  Map<String, String> grants = {};
  String? grantsSig;

  /// Names [adminId] an admin who may post, signed by [ownerKeys] (whose key must be this room's).
  void grant(Keys ownerKeys, String adminId) {
    if (ownerKeys.publicHex != owner) throw StateError('only the owner names admins');
    final sig = ownerKeys.sign('ghost-circle admin|$owner|$adminId');
    grants = sortedMap({...grants, adminId: toHex(sig)});
    grantsVersion += 1;
    grantsSig = toHex(ownerKeys.sign('ghost-circle grants|$owner|$grantsVersion|${jsonEncode(grants)}'));
  }

  /// What a join says of it (the `ro` of [Hub.join]).
  Map<String, Object?> joinJson() => {
        'base': base,
        'owner': owner,
        'gv': grantsVersion,
        'g': grants,
        if (grantsSig != null) 'gs': grantsSig,
      };
}

/// A map of [m]'s entries with the keys sorted (by UTF-16 code unit, as the app's sort does).
Map<String, T> sortedMap<T>(Map<String, T> m) {
  final keys = m.keys.toList()..sort();
  return {for (final k in keys) k: m[k] as T};
}
