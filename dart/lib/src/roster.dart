/// A space's roles, signed by its owner or an admin (`lib/voice/roles.dart`, `core/src/roster.rs`): who may write,
/// moderate, remove and ban. Every device enforces what the roster says of what it hears, since the relay checks none
/// of it; a roster is believed only where its signature checks out and its signer may manage the space.
library;

import 'dart:convert';
import 'dart:typed_data';

import 'crypto.dart';
import 'space.dart';

/// What a role lets someone do. The order is the app's, and is the order a role's list is written in.
enum Perm {
  speak,
  video,
  chat,
  invite,
  muteOthers,
  removeMembers,
  ban,
  manageMessages,
  uploadFiles,
  manageFiles,

  /// Writes under a post, in its thread, without starting one: a feed where leaders post and everyone comments. Send
  /// messages ([chat]) covers it, so a role with chat need not name it; new permissions go at the end.
  comment;

  /// What writing takes: [comment] in a thread, [chat] anywhere else.
  static Perm toWrite({required bool inThread}) => inThread ? comment : chat;

  /// The permission a word names, or null.
  static Perm? of(String s) {
    for (final p in values) {
      if (p.name == s) return p;
    }
    return null;
  }
}

/// The permissions a space of [kind] has.
Set<Perm> permsOf(SpaceKind kind) => {
      for (final p in Perm.values)
        if (kind == SpaceKind.files || (p != Perm.uploadFiles && p != Perm.manageFiles)) p,
    };

/// A role.
class Role {
  Role({
    required this.id,
    required this.name,
    required this.rank,
    required Iterable<Perm> perms,
    List<String>? extra,
    this.color,
    Map<String, Object?>? rest,
  })  : perms = {...perms},
        extra = extra ?? [],
        rest = rest ?? {};

  static const admin = 'admin';
  static const moderator = 'moderator';
  static const member = 'member';

  String id;
  String name;
  Set<Perm> perms;

  /// Permissions from a newer build, kept as they came.
  List<String> extra;

  /// Higher outranks lower.
  int rank;

  /// `#rrggbb`.
  String? color;

  /// Anything else a newer build wrote, kept so its signature still checks out.
  Map<String, Object?> rest;

  /// Admin, Moderator and Member, as a new space has them.
  static List<Role> defaultsFor(SpaceKind kind) {
    final files = kind == SpaceKind.files;
    return [
      // Send messages covers comment, so the admins' role doesn't name it: a new space's roster reads as it did.
      Role(id: admin, name: 'Admin', rank: 30, perms: permsOf(kind).difference({Perm.comment})),
      Role(
        id: moderator,
        name: 'Moderator',
        rank: 20,
        perms: [
          Perm.speak,
          Perm.video,
          Perm.chat,
          Perm.invite,
          Perm.muteOthers,
          Perm.removeMembers,
          Perm.manageMessages,
          if (files) ...[Perm.uploadFiles, Perm.manageFiles],
        ],
      ),
      Role(
        id: member,
        name: 'Member',
        rank: 10,
        perms: [Perm.speak, Perm.video, Perm.chat, Perm.invite, if (files) Perm.uploadFiles],
      ),
    ];
  }

  /// As written into a roster: unknown fields first, then id, name, permissions in the app's order, rank, colour.
  Map<String, Object?> toJson() => {
        for (final e in rest.entries)
          if (e.value != null && !const {'id', 'n', 'p', 'r', 'c'}.contains(e.key)) e.key: e.value,
        'id': id,
        'n': name,
        'p': [
          for (final p in Perm.values)
            if (perms.contains(p)) p.name,
          ...extra,
        ],
        'r': rank,
        if (color != null) 'c': color,
      };

  static Role? fromJson(Object? j) {
    if (j is! Map<String, Object?>) return null;
    final id = j['id'], n = j['n'], r = j['r'], p = j['p'];
    if (id is! String || n is! String || r is! int || p is! List) return null;
    final names = [for (final x in p) x is String ? x : jsonEncode(x)];
    final c = j['c'];
    return Role(
      id: id,
      name: n,
      rank: r,
      perms: names.map(Perm.of).whereType<Perm>(),
      extra: names.where((x) => Perm.of(x) == null).toList(),
      color: c is String && RegExp(r'^#[0-9a-fA-F]{6}$').hasMatch(c) ? c.toLowerCase() : null,
      rest: {
        for (final e in j.entries)
          if (!const {'id', 'n', 'p', 'r', 'c'}.contains(e.key)) e.key: e.value,
      },
    );
  }

  Role clone() => Role(id: id, name: name, rank: rank, perms: perms, extra: [...extra], color: color, rest: {...rest});
}

/// A space's roster: its roles, who holds which, who is banned or muted, and the signature that makes it believed.
class Roster {
  Roster({
    required this.owner,
    this.version = 0,
    List<Role>? roles,
    Map<String, String>? assigned,
    Map<String, String>? adminGrants,
    Iterable<String>? banned,
    Iterable<String>? muted,
    this.newcomer = Role.member,
    this.by,
    this.byKey,
    this.sig,
  })  : roles = roles ?? [],
        assigned = assigned ?? {},
        adminGrants = adminGrants ?? {},
        banned = {...?banned},
        muted = {...?muted};

  /// The owner's public key (33 bytes as hex); empty for a space with no owner.
  String owner;

  /// Only a higher version replaces one held.
  int version;
  List<Role> roles;

  /// Name → role id.
  Map<String, String> assigned;

  /// Name → the owner's signature naming them admin (128 hex).
  Map<String, String> adminGrants;
  Set<String> banned;
  Set<String> muted;

  /// The role of anyone not assigned one.
  String newcomer;
  String? by;
  String? byKey;
  String? sig;

  /// A new space's roster: the default roles, nobody assigned.
  factory Roster.first(String owner, SpaceKind kind) => Roster(owner: owner, roles: Role.defaultsFor(kind));

  String get _ownerId {
    try {
      return idOf(fromHex(owner));
    } on FormatException {
      return '';
    }
  }

  bool get hasOwner => owner.isNotEmpty;

  bool isOwner(String id) => hasOwner && id == _ownerId;

  List<Role> get _roles => roles.isNotEmpty ? roles : Role.defaultsFor(SpaceKind.voice);

  Role? roleById(String id) {
    for (final r in _roles) {
      if (r.id == id) return r;
    }
    return null;
  }

  /// The message an owner signs to name [id] an admin.
  static Uint8List grantMessage(String owner, String id) => utf8Bytes('ghost-hangout admin|$owner|$id');

  bool _granted(String id) {
    final g = adminGrants[id];
    if (g == null || !hasOwner) return false;
    try {
      return verify(fromHex(owner), grantMessage(owner, id), fromHex(g));
    } on FormatException {
      return false;
    }
  }

  /// The role [id] holds.
  Role roleOf(String id) {
    final defaults = Role.defaultsFor(SpaceKind.voice);
    if (isOwner(id)) return roleById(Role.admin) ?? defaults[0];
    var named = assigned[id] ?? newcomer;
    if (named == Role.admin && !_granted(id)) named = newcomer == Role.admin ? Role.member : newcomer;
    return roleById(named) ?? roleById(Role.member) ?? defaults[2];
  }

  /// Whether [id] may do [p].
  bool can(String id, Perm p) {
    if (isOwner(id)) return true;
    if (banned.contains(id)) return false;
    if (p == Perm.speak && muted.contains(id)) return false;
    final perms = hasOwner ? roleOf(id).perms : Role.defaultsFor(SpaceKind.voice)[2].perms;
    // Whoever may send messages may comment.
    return perms.contains(p) || (p == Perm.comment && perms.contains(Perm.chat));
  }

  /// Whether [id] may change the roster.
  bool canManage(String id) => isOwner(id) || (hasOwner && roleOf(id).id == Role.admin);

  /// Whether [actor] is above [target].
  bool outranks(String actor, String target) {
    if (actor == target || isOwner(target)) return false;
    if (isOwner(actor)) return true;
    return roleOf(actor).rank > roleOf(target).rank;
  }

  Map<String, Object?> _body() => {
        'o': owner,
        'v': version,
        'roles': [for (final r in roles) r.toJson()],
        'a': sortedMap(assigned),
        'g': sortedMap(adminGrants),
        'b': banned.toList()..sort(),
        'm': muted.toList()..sort(),
        'n': newcomer,
        'by': by,
        'k': byKey,
      };

  /// What is signed: `ghost-hangout roster|` and the roster as JSON, its signer in it.
  Uint8List signedBytes() => utf8Bytes('ghost-hangout roster|${jsonEncode(_body())}');

  /// As said in a space's chat.
  Map<String, Object?> toJson() => {..._body(), 's': sig};

  static Roster? fromJson(Object? j) {
    if (j is! Map<String, Object?>) return null;
    final o = j['o'], v = j['v'];
    if (o is! String || v is! int) return null;
    String str(Object? x) => x is String ? x : jsonEncode(x);
    Map<String, String> strs(Object? x) =>
        x is Map<String, Object?> ? {for (final e in x.entries) e.key: str(e.value)} : {};
    Set<String> set(Object? x) => x is List ? {for (final e in x) str(e)} : {};
    String? opt(Object? x) => x is String ? x : null;
    final roles = j['roles'];
    return Roster(
      owner: o,
      version: v,
      roles: roles is List ? roles.map(Role.fromJson).whereType<Role>().toList() : [],
      assigned: strs(j['a']),
      adminGrants: strs(j['g']),
      banned: set(j['b']),
      muted: set(j['m']),
      newcomer: opt(j['n']) ?? Role.member,
      by: opt(j['by']),
      byKey: opt(j['k']),
      sig: opt(j['s']),
    );
  }

  /// Whether this roster is to be believed for a space owned by [spaceOwner].
  bool trustedFor(String spaceOwner) {
    if (spaceOwner.isEmpty || owner != spaceOwner) return false;
    final by = this.by, byKey = this.byKey, sig = this.sig;
    if (by == null || byKey == null || sig == null) return false;
    Uint8List k, s;
    try {
      k = fromHex(byKey);
      s = fromHex(sig);
    } on FormatException {
      return false;
    }
    if (idOf(k) != by || !verify(k, signedBytes(), s) || !canManage(by)) return false;
    for (final e in assigned.entries) {
      if (e.value == Role.admin && !_granted(e.key)) return false;
    }
    final oid = _ownerId;
    if (banned.contains(oid) || muted.contains(oid)) return false;
    return roleById(Role.admin) != null && roleById(newcomer) != null && newcomer != Role.admin;
  }

  Roster clone() => Roster(
        owner: owner,
        version: version,
        roles: [for (final r in roles) r.clone()],
        assigned: {...assigned},
        adminGrants: {...adminGrants},
        banned: banned,
        muted: muted,
        newcomer: newcomer,
        by: by,
        byKey: byKey,
        sig: sig,
      );

  /// The next version, unsigned: change what you like, then [signedBy].
  Roster next() => clone()
    ..version = version + 1
    ..by = null
    ..byKey = null
    ..sig = null;

  /// This roster signed by [keys].
  Roster signedBy(Keys keys) {
    final r = clone()
      ..by = keys.id
      ..byKey = keys.publicHex
      ..sig = null;
    r.sig = toHex(keys.sign(r.signedBytes()));
    return r;
  }

  /// Names [id] an admin: only the owner can.
  void grantAdmin(Keys ownerKeys, String id) {
    adminGrants[id] = toHex(ownerKeys.sign(grantMessage(owner, id)));
    assigned[id] = Role.admin;
  }
}
