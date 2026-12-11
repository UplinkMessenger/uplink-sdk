/// A space's chat (`lib/voice/hangout.dart`, `HangoutRoom`; `core/src/chat.rs`): its room on the hub, sealed with the
/// space's key, where messages, edits, deletions, the roster and moderation are said. Each packet is JSON with its
/// kind in `t`.
///
/// History: the hub keeps the newest kept packets of a room (a message, an edit, a deletion, the roster) for whoever
/// joins later; coming in, a device also asks (`sync?`) for what it missed, and the one there with the lowest name
/// answers (`hist`), so one copy comes back, not one from each.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'automod.dart';
import 'automod_signed.dart';
import 'crypto.dart';
import 'embed.dart';
import 'hub.dart';
import 'roster.dart';
import 'space.dart';

/// The most messages kept here and handed to someone catching up.
const keepMessages = 5000;

/// The most bytes in a message as said, to go in one of the hub's packets (64 KB, sealed) and one lot of a history.
const messageMost = 48000;
const _answerMost = 1000;

/// The most approvals kept for one message, one for each moderator; the one heard first goes when another comes.
const _approvalsEach = 8;

/// Approvals handed on in lots of this many.
const _approvalsLot = 100;

/// The most signers whose rules are kept waiting; the one heard first goes when another comes.
const _waitingMost = 8;

bool _isCount(Object? v) => v is int && v >= 0;

String _cut(String s, int most) {
  final runes = s.runes;
  return runes.length <= most ? s : String.fromCharCodes(runes.take(most));
}

/// A message in a space's chat.
class Message {
  Message({
    required this.id,
    required this.from,
    required this.name,
    required this.text,
    required this.at,
    this.edited,
    this.replyTo,
    this.thread,
    this.embeds = const [],
    Map<String, Object?>? raw,
  }) : raw = raw ?? {};

  /// 16 hex digits, made by its writer.
  final String id;

  /// Its writer's name on the hub, as the hub said it.
  final String from;

  /// The name its writer wrote under; where the automod finds it unfit, a stand-in ([automodStandIn]).
  String name;

  /// The words.
  String text;

  /// When it was written, in milliseconds since 1970.
  final int at;

  /// When it was last edited.
  int? edited;

  /// The message it replies to.
  final String? replyTo;

  /// The thread it is in: the id of the message the thread hangs from.
  final String? thread;

  /// Its cards ([Embed]): what an app built on Uplink put in it.
  final List<Embed> embeds;

  /// Everything it said, for what this library doesn't read yet (files, stickers, polls…).
  Map<String, Object?> raw;

  /// Where the automod held or blocked it ([SpaceChat.held]): why. On this install's own message, held: the others see
  /// it only once a moderator lets it through.
  AutomodVerdict? automod;

  /// The message as said in the room: who wrote it is not in it, since the hub says who sent it.
  Map<String, Object?> toJson() => {
        'id': id,
        'x': embeds.isEmpty ? text : Embed.fallback(text, embeds),
        'at': at,
        'n': name,
        if (embeds.isNotEmpty) 'w': text,
        if (embeds.isNotEmpty) 'em': [for (final e in embeds) e.toJson()],
        if (edited != null) 'ed': edited,
        if (replyTo != null) 'rp': {'id': replyTo},
        if (thread != null) 'th': thread,
      };

  /// A message from what [from] said; null where it is not one.
  static Message? fromJson(Map<String, Object?> j, String from) {
    final id = j['id'], x = j['x'], at = j['at'];
    if (id is! String || x is! String || !_isCount(at)) return null;
    final embeds = Embed.listFromJson(j['em']);
    final extras = j.containsKey('a') || j.containsKey('st') || j.containsKey('pl') || embeds.isNotEmpty;
    final w = j['w'];
    final text = (extras ? (w is String ? w : '') : x).trim();
    if (text.isEmpty && !extras) return null;
    final th = j['th'];
    final rp = j['rp'];
    final n = j['n'];
    final ed = j['ed'];
    return Message(
      id: id,
      from: from,
      name: n is String ? n.trim() : '',
      text: _cut(text, 4000),
      at: at as int,
      edited: _isCount(ed) ? ed as int : null,
      replyTo: rp is Map && rp['id'] is String ? rp['id'] as String : null,
      thread: th is String && th.isNotEmpty && th.length <= 64 && th != id ? th : null,
      embeds: embeds,
      raw: j,
    );
  }

  Map<String, Object?> _stored() => {...(raw.isNotEmpty ? raw : toJson()), 'f': from};

  @override
  String toString() => 'Message($name: $text)';
}

/// What the automod reads of a message: its words, and its cards' titles and lines.
String automodText(Message m) => [
      m.text,
      for (final e in m.embeds) ...[e.title, e.description, e.footer, for (final f in e.fields) '${f.name} ${f.value}'],
    ].join('\n');

/// A message the automod held or blocked, and why: for a moderator to let through ([SpaceChat.approve]) or take away.
class HeldMessage {
  HeldMessage._(this.message, this._verdict);
  final Message message;
  AutomodVerdict _verdict;

  /// Why, under the rules held now.
  AutomodVerdict get verdict => _verdict;
}

/// Someone in the space's chat.
class Person {
  const Person({required this.id, required this.name, this.username});
  final String id;
  final String name;
  final String? username;
}

/// What happens in a space's chat.
sealed class ChatEvent {
  const ChatEvent();
}

/// A message, new or caught up on.
final class MessageEvent extends ChatEvent {
  const MessageEvent(this.message);
  final Message message;
}

/// A message was edited.
final class EditedEvent extends ChatEvent {
  const EditedEvent(this.id, this.text);
  final String id;
  final String text;
}

/// A message was taken away.
final class DeletedEvent extends ChatEvent {
  const DeletedEvent(this.id);
  final String id;
}

/// Someone said who they are.
final class HelloEvent extends ChatEvent {
  const HelloEvent(this.person);
  final Person person;
}

/// Someone left.
final class LeftEvent extends ChatEvent {
  const LeftEvent(this.id);
  final String id;
}

/// Someone started or stopped typing.
final class TypingEvent extends ChatEvent {
  const TypingEvent(this.id, this.on);
  final String id;
  final bool on;
}

/// A newer roster was taken.
final class RosterEvent extends ChatEvent {
  const RosterEvent(this.roster);
  final Roster roster;
}

/// The automod held or blocked a message ([SpaceChat.held]); a moderator may let it through.
final class HeldEvent extends ChatEvent {
  const HeldEvent(this.message, this.verdict);
  final Message message;
  final AutomodVerdict verdict;
}

/// A held message was let through: a [MessageEvent] follows. [by] is the moderator who let it through, the signer of
/// rules that let it through, or its writer, who edited it into one that is fine. For one's own, held as it went, the
/// mark is gone ([Message.automod]) and nothing follows: it was shown here all along.
final class ReleasedEvent extends ChatEvent {
  const ReleasedEvent(this.id, this.by);
  final String id;
  final String by;
}

/// The space's automod rules changed.
final class AutomodEvent extends ChatEvent {
  const AutomodEvent(this.rules);
  final AutomodRules rules;
}

/// This install was put out of the space.
final class RemovedEvent extends ChatEvent {
  const RemovedEvent({required this.banned});
  final bool banned;
}

/// The relay connection closed.
final class ChatClosed extends ChatEvent {
  const ChatClosed([this.code]);

  /// As [HubClosed.code] said it.
  final int? code;
}

/// What the automod would block, not sent: `blocked by the automod: <category>`.
class AutomodBlocked implements Exception {
  const AutomodBlocked(this.verdict);
  final AutomodVerdict verdict;

  /// What the worst found is: `slur`, `hate`…
  String get category => verdict.reasons.first.category;
  @override
  String toString() => 'blocked by the automod: $category';
}

/// Something this install's roles don't allow.
class NotAllowed implements Exception {
  const NotAllowed(this.message);
  final String message;
  @override
  String toString() => 'not allowed: $message';
}

int _order(Message a, Message b) {
  final d = a.at - b.at;
  return d != 0 ? d : a.id.compareTo(b.id);
}

/// A space's chat, open: joined on the hub, hearing and saying.
class SpaceChat {
  SpaceChat._(this.hub, this.space, this._name)
      : room = space.chatRoom,
        _roster = Roster.first(space.owner, space.kind) {
    // Listen before joining: the room's kept packets come right after the join's answer.
    _sub = hub.events.listen(_hubSaid);
  }

  final Hub hub;
  final Space space;
  final String room;
  String _name;
  Roster _roster;

  /// Oldest first, by when written and then id.
  final _messages = <Message>[];
  final _byId = <String, Message>{};
  final _present = <String, Person>{};

  /// The space's automod rules as signed; null: none yet, so the default's.
  SpaceAutomod? _automod;

  /// Rules heard that are signed rightly by someone the roster held doesn't let set them yet, by signer, each signer's
  /// newest (the one heard last at the back): taken when a newer roster lets their signer set them, since an admin's
  /// rules can come before the roster that names them admin. One per signer, so rules a member signs for themselves
  /// can't push out an admin's.
  final _waiting = <String, SpaceAutomod>{};

  /// Messages the automod held or blocked, by id, until a moderator lets them through or takes them away.
  final _held = <String, HeldMessage>{};

  /// Approvals heard, by message id and then by signer, each signer's newest edit: a message may come after its
  /// approval, and newcomers are handed them. One per signer, so one who may not let a message through can't push out
  /// the approval of one who may.
  final _approvals = <String, Map<String, AutomodApproval>>{};
  final _events = StreamController<ChatEvent>.broadcast(sync: true);
  late final StreamSubscription<HubEvent> _sub;

  /// Joins [space]'s chat on [hub], as [name], and asks for what was missed.
  ///
  /// [roster] is one held from before (kept from a [RosterEvent], say), believed where it is signed for the space's
  /// owner: the hub keeps only a room's newest packets, so a roster said long ago may no longer be among them.
  static Future<SpaceChat> open(Hub hub, Space space, String name, {Roster? roster}) async {
    final chat = SpaceChat._(hub, space, name);
    if (roster != null && roster.version > chat._roster.version && roster.trustedFor(space.owner)) {
      chat._roster = roster.clone();
    }
    try {
      await hub.join(chat.room, space.chatToken);
    } catch (_) {
      await chat._sub.cancel();
      rethrow;
    }
    chat._greet(null, ask: true);
    chat._askSync();
    return chat;
  }

  /// Everything that happens from now on.
  Stream<ChatEvent> get events => _events.stream;

  /// The first thing that happens from now on that [pick] answers something for (not null).
  Future<R> next<R extends Object>(R? Function(ChatEvent e) pick, {Duration timeout = const Duration(seconds: 10)}) =>
      firstPicked(events, pick, timeout);

  /// The messages held, oldest first.
  List<Message> get messages => List.unmodifiable(_messages);

  /// Who has said they are here.
  List<Person> get people => List.unmodifiable(_present.values);

  /// The roster believed now.
  Roster get roster => _roster.clone();

  // --- the automod (automod/README.md) ----------------------------------------------------------------------------

  /// The space's automod rules: as its owner or an admin set them, else the default (on, standard).
  AutomodRules get automod => _automod?.rules ?? AutomodRules.defaults;

  /// The messages the automod held or blocked, oldest first, with why: for a moderator to let through or take away.
  List<HeldMessage> get held =>
      List.unmodifiable(_held.values.toList()..sort((a, b) => _order(a.message, b.message)));

  /// Whether this install may review what the automod holds: the owner, and whoever may manage messages.
  bool get mayReview => _exempt(_me);

  /// Sets the space's automod rules for everyone in it, signed. Only the owner and admins can.
  void setAutomod(AutomodRules rules) {
    if (!_roster.canManage(_me)) throw const NotAllowed('only the owner and admins set the automod');
    final next = SpaceAutomod.sign(room, rules, (_automod?.version ?? 0) + 1, hub.keys);
    _say({'t': 'automod', 'a': next.toJson()}, keep: true);
    _takeAutomod(next);
  }

  /// Lets a held or blocked message through, for everyone: the owner, or one who manages messages above its writer.
  void approve(String id) {
    final h = _held[id];
    if (h == null) throw ArgumentError('no such held message');
    final a = AutomodApproval.sign(room, id, h.message.edited ?? 0, hub.keys);
    if (!a.countsFor(h.message.from, _roster)) throw const NotAllowed("you can't let their messages through");
    _say({'t': 'amok', 'a': a.toJson()}, keep: true);
    _takeApproval(a);
  }

  /// Whose messages the automod doesn't look at: the owner's, and those of whoever may manage messages.
  bool _exempt(String id) => _roster.isOwner(id) || _roster.can(id, Perm.manageMessages);

  /// [name] as others are shown it: a stand-in where the automod finds it unfit.
  String _shownName(String id, String name) =>
      id == _me || _exempt(id) || automodCheckName(name, automod).ok ? name : automodStandIn(id);

  /// A message heard (or handed on): shown, or held for review. Answers whether it was new.
  bool _consider(Message msg) {
    if (_byId.containsKey(msg.id) || _held.containsKey(msg.id)) return false;
    msg.name = _shownName(msg.from, msg.name);
    final verdict = _verdict(msg);
    if (verdict != null) {
      msg.automod = verdict;
      _held[msg.id] = HeldMessage._(msg, verdict);
      // The newest kept, as many as the chat keeps.
      while (_held.length > keepMessages) {
        _held.remove(_held.keys.first);
      }
      _emit(HeldEvent(msg, verdict));
      return true;
    }
    if (_add(msg)) _emit(MessageEvent(msg));
    return true;
  }

  /// Why [msg] is held or blocked; null where it is shown (its writer's own, a moderator's, let through, or fine).
  AutomodVerdict? _verdict(Message msg) {
    if (msg.from == _me || _exempt(msg.from)) return null;
    if (_letThrough(msg)) return null;
    final v = automodCheck(automodText(msg), automod);
    return v.action == AutomodAction.allow ? null : v;
  }

  void _release(String id, String by) {
    final h = _held.remove(id);
    if (h == null) return;
    h.message.automod = null;
    _emit(ReleasedEvent(id, by));
    if (_add(h.message)) _emit(MessageEvent(h.message));
  }

  /// Whether a moderator let [msg] through as it stands: an approval of it, of its last edit or later, by one who may
  /// let its writer's messages through under the roster held now.
  bool _letThrough(Message msg) {
    final each = _approvals[msg.id];
    if (each == null) return false;
    final edited = msg.edited ?? 0;
    return each.values.any((a) => a.edited >= edited && a.countsFor(msg.from, _roster));
  }

  void _takeApproval(AutomodApproval a) {
    // Of a message known here, from one who may not let its writer's messages through: passed over.
    final known = _byId[a.id] ?? _held[a.id]?.message;
    if (known != null && !a.countsFor(known.from, _roster)) return;
    final each = _approvals.putIfAbsent(a.id, () => {});
    final had = each[a.by];
    if (had != null && had.edited >= a.edited) return;
    each[a.by] = a;
    while (each.length > _approvalsEach) {
      each.remove(each.keys.first);
    }
    while (_approvals.length > keepMessages) {
      _approvals.remove(_approvals.keys.first);
    }
    final h = _held[a.id];
    if (h != null && _verdict(h.message) == null) _release(a.id, a.by);
    // This install's own, held as it went and now let through: no longer marked.
    final own = _byId[a.id];
    if (own != null && own.from == _me && own.automod != null && _letThrough(own)) {
      own.automod = null;
      // Told so: it was shown here all along, so no MessageEvent follows.
      _emit(ReleasedEvent(a.id, a.by));
    }
  }

  /// What is held, looked at again (new rules, or a new roster that may make its writer, or whoever let it through, a
  /// moderator): what is now fine is shown, the rest keeps why under what is held now.
  void _lookAgain(String by) {
    for (final MapEntry(key: id, value: h) in _held.entries.toList()) {
      final v = _verdict(h.message);
      if (v == null) {
        _release(id, by);
      } else {
        h._verdict = v;
        h.message.automod = v;
      }
    }
  }

  void _takeAutomod(SpaceAutomod a) {
    _automod = a;
    _waiting.removeWhere((_, w) => !w.newerThan(a));
    _emit(AutomodEvent(a.rules));
    // What the new rules let through is shown now.
    _lookAgain(a.by);
  }

  String get _me => hub.id;

  void _emit(ChatEvent e) {
    if (!_events.isClosed) _events.add(e);
  }

  void _hubSaid(HubEvent e) {
    switch (e) {
      case RoomPacket(room: final r, :final from, :final payload) when r == room:
        _heard(from, payload);
      case RoomWent(room: final r, :final id) when r == room:
        _present.remove(id);
        _emit(LeftEvent(id));
      // A newcomer is told who is here: once, to them alone.
      case RoomCame(room: final r, :final id) when r == room:
        _greet(id);
      case HubClosed(:final code):
        _emit(ChatClosed(code));
        _sub.cancel();
        _events.close();
      default:
    }
  }

  bool _add(Message m) {
    if (_byId.containsKey(m.id)) return false;
    _byId[m.id] = m;
    // Mostly at the end: find the place from the back.
    var i = _messages.length;
    while (i > 0 && _order(_messages[i - 1], m) > 0) {
      i--;
    }
    _messages.insert(i, m);
    while (_messages.length > keepMessages) {
      _byId.remove(_messages.removeAt(0).id);
    }
    return true;
  }

  void _say(Map<String, Object?> what, {bool keep = false, String? to}) {
    final sealed = seal(space.key, utf8Bytes(jsonEncode(what)));
    if (to != null && !keep) {
      hub.sendRoomTo(room, to, sealed);
    } else {
      hub.sendRoom(room, sealed, keep: keep);
    }
  }

  void _greet(String? to, {bool ask = false}) {
    try {
      _say({'t': 'hi', 'n': _name, 'a': false, if (ask) 'q': true}, to: to);
    } on HubException {
      // closed: nothing to greet
    }
  }

  void _askSync() {
    try {
      _say({
        't': 'sync?',
        'since': _messages.isEmpty ? 0 : _messages.last.at,
        'v': _roster.version,
        'av': 0,
        'pv': 0,
        'amv': _automod?.version ?? 0,
      });
    } on HubException {
      // closed
    }
  }

  /// Writes [text] in the chat. Answers the message as sent.
  ///
  /// [embeds] are cards under the words ([Embed]); with them [text] may be empty. A card a reader would leave off is
  /// refused, as is a message too big for one of the hub's packets.
  Future<Message> send(String text, {String? replyTo, String? thread, List<Embed> embeds = const []}) async {
    final t = text.trim();
    if (t.isEmpty && embeds.isEmpty) throw ArgumentError('nothing to send');
    if (embeds.length > Embed.most) throw ArgumentError('a message has ${Embed.most} embeds at most');
    for (final e in embeds) {
      e.check();
    }
    // As every reader will read them: trimmed and cut.
    final read = [for (final e in embeds) Embed.fromJson(jsonDecode(jsonEncode(e.toJson())))].whereType<Embed>().toList();
    if (!_roster.can(_me, Perm.toWrite(inThread: thread != null))) {
      throw NotAllowed(_roster.can(_me, Perm.comment) ? "this space's roles let you comment, not post" : "this space's roles don't let you write");
    }
    // What the automod would block isn't sent at all; what it would hold goes, and waits for a moderator.
    final draft = Message(id: '', from: _me, name: _name, text: t, at: 0, embeds: read);
    final verdict = _exempt(_me) ? null : automodCheck(automodText(draft), automod);
    if (verdict != null && verdict.action == AutomodAction.block) throw AutomodBlocked(verdict);
    final m = Message(
      id: toHex(randomBytes(8)),
      from: _me,
      name: _name,
      text: _cut(t, 4000),
      at: DateTime.now().millisecondsSinceEpoch,
      replyTo: replyTo,
      thread: thread,
      embeds: read,
    );
    m.raw = m.toJson();
    if (verdict != null && verdict.action == AutomodAction.hold) m.automod = verdict;
    if (utf8.encode(jsonEncode(m.raw)).length > messageMost) throw ArgumentError('too big: a message is $messageMost bytes at most');
    _say({'t': 'msg', ...m.toJson()}, keep: true);
    _add(m);
    return m;
  }

  /// Edits one of this install's own messages.
  void edit(String id, String text) {
    final m = _byId[id];
    if (m == null) throw ArgumentError('no such message');
    if (m.from != _me) throw const NotAllowed('only its writer edits a message');
    final t = text.trim();
    // As a message is sent: what the automod would block isn't, what it would hold is marked held.
    final draft = Message(id: id, from: _me, name: _name, text: t, at: m.at, embeds: m.embeds);
    final verdict = _exempt(_me) ? null : automodCheck(automodText(draft), automod);
    if (verdict != null && verdict.action == AutomodAction.block) throw AutomodBlocked(verdict);
    final at = DateTime.now().millisecondsSinceEpoch;
    m
      ..text = t
      ..edited = at
      ..automod = verdict != null && verdict.action == AutomodAction.hold ? verdict : null;
    _say({'t': 'edit', 'id': id, 'x': t, 'ed': at}, keep: true);
  }

  /// Takes a message away: one's own, or anyone's below one with the right to manage messages.
  void delete(String id) {
    final m = _byId[id] ?? _held[id]?.message;
    final r = _roster;
    if (m != null &&
        !(m.from == _me || r.isOwner(_me) || (r.can(_me, Perm.manageMessages) && r.outranks(_me, m.from)))) {
      throw const NotAllowed("you can't delete that message");
    }
    _say({'t': 'del', 'id': id}, keep: true);
    _drop(id);
  }

  /// Says this install is typing, or stopped.
  void typing(bool on) => _say({'t': 'typing', 'on': on});

  /// Signs and says a new roster, made by [change] from the one held. Only the owner and admins can.
  Roster updateRoster(void Function(Roster r) change) {
    if (!_roster.canManage(_me)) throw const NotAllowed('only the owner and admins change the roles');
    final n = _roster.next();
    change(n);
    final signed = n.signedBy(hub.keys);
    if (!signed.trustedFor(space.owner)) throw const NotAllowed('that roster would not be believed');
    _say({'t': 'roster', 'r': signed.toJson()}, keep: true);
    _takeRoster(signed);
    return signed;
  }

  /// Bans [id] for good and puts them out now.
  void ban(String id) {
    if (!_roster.can(_me, Perm.ban) || !_roster.outranks(_me, id)) throw const NotAllowed("you can't ban them");
    updateRoster((r) => r.banned.add(id));
    _say({'t': 'kick', 'to': id});
  }

  /// Lets [id] back in.
  void unban(String id) => updateRoster((r) => r.banned.remove(id));

  /// Mutes [id] in the space's calls, for everyone (`on: false` lifts it). Written in the roster, so only the owner
  /// and admins can.
  void mute(String id, {bool on = true}) {
    if (!_roster.can(_me, Perm.muteOthers) || !_roster.outranks(_me, id)) throw const NotAllowed("you can't mute them");
    updateRoster((r) => on ? r.muted.add(id) : r.muted.remove(id));
  }

  /// The name this install writes under.
  String get name => _name;

  /// Writes under [name] from now on, and tells everyone here.
  void rename(String name) {
    _name = name.trim();
    _greet(null);
  }

  /// Says the roster held again, kept, so the hub keeps it among the room's newest packets for whoever joins later.
  /// The hub keeps only so many (300 by default); in a busy space a keeper says it again now and then. It is the same
  /// signed roster, so nobody holding it changes anything. Does nothing where no one has signed one yet.
  void announceRoster() {
    if (_roster.sig == null) return;
    _say({'t': 'roster', 'r': _roster.toJson()}, keep: true);
  }

  /// Gives [id] a role (`moderator`, `member`, or one of the space's own). Admin is [grantAdmin].
  void setRole(String id, String role) {
    if (role == Role.admin) return grantAdmin(id);
    updateRoster((r) {
      r.assigned[id] = role;
      r.adminGrants.remove(id);
    });
  }

  /// Names [id] an admin: only the owner can.
  void grantAdmin(String id) {
    if (!_roster.isOwner(hub.keys.id)) throw const NotAllowed('only the owner names admins');
    updateRoster((r) => r.grantAdmin(hub.keys, id));
  }

  /// Puts [id] out now; they can come back.
  void remove(String id) {
    if (!_roster.can(_me, Perm.removeMembers) || !_roster.outranks(_me, id)) {
      throw const NotAllowed("you can't remove them");
    }
    _say({'t': 'kick', 'to': id});
  }

  /// Leaves the chat's room.
  Future<void> close() async {
    await _sub.cancel();
    if (!hub.closed) hub.leave(room);
    if (!_events.isClosed) await _events.close();
  }

  void _drop(String id) {
    if (_held.remove(id) != null) {
      _emit(DeletedEvent(id));
      return;
    }
    final m = _byId.remove(id);
    if (m == null) return;
    _messages.remove(m);
    _emit(DeletedEvent(id));
  }

  void _takeRoster(Roster r) {
    _roster = r;
    _emit(RosterEvent(r.clone()));
    // The newest of the rules waiting that this roster lets their signer set (each signature checked as it came).
    SpaceAutomod? best;
    for (final w in _waiting.values) {
      if (r.canManage(w.by) && w.newerThan(best)) best = w;
    }
    if (best != null && best.newerThan(_automod)) {
      _takeAutomod(best);
    } else if (_held.isNotEmpty) {
      _lookAgain(r.by ?? '');
    }
  }

  /// Whether this install answers [asker]'s catching up: the lowest name of those here besides them.
  bool _answers(String asker) {
    String? lowest;
    for (final id in _present.keys) {
      if (id != asker && (lowest == null || id.compareTo(lowest) < 0)) lowest = id;
    }
    return lowest == null || _me.compareTo(lowest) <= 0;
  }

  void _heard(String from, Uint8List payload) {
    final clear = _openSealed(space.key, payload);
    if (clear == null) return;
    Map<String, Object?> m;
    try {
      final v = jsonDecode(utf8.decode(clear));
      if (v is! Map<String, Object?>) return;
      m = v;
    } on FormatException {
      return;
    }
    final me = _me;
    if (m['to'] is String && m['to'] != me) return;
    final roster = _roster;
    if (roster.banned.contains(from)) return;
    bool can(Perm p) => roster.can(from, p);
    switch (m['t']) {
      case 'typing':
        if (from != me) _emit(TypingEvent(from, m['on'] == true));
      case 'hi':
        if (from == me) break;
        final n = m['n'], u = m['u'];
        final p = Person(id: from, name: _shownName(from, n is String ? n.trim() : ''), username: u is String ? u : null);
        _present[from] = p;
        _emit(HelloEvent(p));
        if (m['q'] == true) _greet(from);
      case 'msg':
        final msg = Message.fromJson(m, from);
        if (msg != null && can(Perm.toWrite(inThread: msg.thread != null))) _consider(msg);
      case 'hist':
        final list = m['m'];
        for (final j in list is List ? list : const []) {
          if (j is! Map<String, Object?> || j['f'] is! String) continue;
          // The writer a history names is held to the roster as a live message's is.
          final msg = Message.fromJson(j, j['f'] as String);
          if (msg != null && roster.can(j['f'] as String, Perm.toWrite(inThread: msg.thread != null))) _consider(msg);
        }
      case 'edit':
        final id = m['id'], x = m['x'], ed = m['ed'];
        if (id is! String || x is! String || !_isCount(ed)) break;
        final held = _held[id];
        if (held != null && held.message.from == from) {
          // Held, and changed: let through where it is fine now.
          held.message
            ..text = x.trim()
            ..edited = ed as int;
          final v = _verdict(held.message);
          if (v == null) {
            _release(id, from);
          } else {
            held._verdict = v;
            held.message.automod = v;
          }
          break;
        }
        final msg = _byId[id];
        if (msg != null && msg.from == from) {
          msg
            ..text = x.trim()
            ..edited = ed as int;
          final v = _verdict(msg);
          if (v != null) {
            // Changed into what the automod holds: taken out of sight until a moderator lets it through.
            _drop(id);
            msg.automod = v;
            _held[id] = HeldMessage._(msg, v);
            _emit(HeldEvent(msg, v));
          } else {
            _emit(EditedEvent(id, x.trim()));
          }
        }
      case 'del':
        final id = m['id'];
        if (id is! String) break;
        final msg = _byId[id] ?? _held[id]?.message;
        if (msg != null &&
            (msg.from == from ||
                roster.isOwner(from) ||
                (can(Perm.manageMessages) && roster.outranks(from, msg.from)))) {
          _drop(id);
        }
      case 'roster':
        final r = Roster.fromJson(m['r']);
        if (r != null && r.version > roster.version && r.trustedFor(space.owner)) _takeRoster(r);
      case 'kick':
        if (m['to'] == me && can(Perm.removeMembers) && roster.outranks(from, me)) {
          _emit(RemovedEvent(banned: roster.banned.contains(me)));
          close();
        }
      case 'sync?':
        if (from != me) _answerSync(from, m, roster);
      case 'automod':
        final a = SpaceAutomod.fromJson(m['a']);
        // Two admins writing the same version at once: the one whose signature sorts last, on every device alike.
        if (a == null || !a.newerThan(_automod) || !a.signedIn(room)) break;
        if (roster.canManage(a.by)) {
          _takeAutomod(a);
        } else if (a.newerThan(_waiting[a.by])) {
          // Signed rightly, by one the roster held doesn't let set them yet: kept until a newer roster does.
          _waiting
            ..remove(a.by)
            ..[a.by] = a;
          while (_waiting.length > _waitingMost) {
            _waiting.remove(_waiting.keys.first);
          }
        }
      case 'amok':
        final a = AutomodApproval.fromJson(m['a']);
        if (a != null && a.by == from && a.signedIn(room)) _takeApproval(a);
      case 'amoks':
        // Approvals handed on with a history: each signed by its moderator, whoever passes it.
        final list = m['a'];
        for (final j in list is List ? list.take(_answerMost) : const []) {
          final a = AutomodApproval.fromJson(j);
          if (a != null && a.signedIn(room)) _takeApproval(a);
        }
    }
  }

  void _answerSync(String from, Map<String, Object?> m, Roster roster) {
    if (_answers(from)) {
      final since = _isCount(m['since']) ? m['since'] as int : 0;
      final haveList = m['have'];
      final have = haveList is List ? haveList.whereType<String>().toSet() : null;
      final fromAt = _isCount(m['from']) ? m['from'] as int : 0;
      final known = [..._messages, for (final h in _held.values) h.message]..sort(_order);
      final all = known
          .where((x) => have == null
              ? x.at > since
              : (x.at >= fromAt || x.at > since) &&
                  !have.contains(x.id.substring(0, x.id.length < 12 ? x.id.length : 12)))
          .toList();
      final missed = all.skip(all.length > _answerMost ? all.length - _answerMost : 0).map((x) => x._stored()).toList();
      // In lots that fit one packet of the relay's 64 KB.
      var lot = <Map<String, Object?>>[];
      var size = 0;
      for (final x in missed) {
        final n = utf8.encode(jsonEncode(x)).length;
        if (size + n > 48000 && lot.isNotEmpty) {
          _say({'t': 'hist', 'to': from, 'm': lot}, to: from);
          lot = [];
          size = 0;
        }
        size += n;
        lot.add(x);
      }
      if (lot.isNotEmpty) _say({'t': 'hist', 'to': from, 'm': lot}, to: from);
      // The approvals of what was handed on, after it: an older build has no case for `amoks` and passes over it.
      final ids = {for (final x in missed) x['id']};
      final approvals = [
        for (final MapEntry(key: id, value: each) in _approvals.entries)
          if (ids.contains(id)) ...[for (final a in each.values) a.toJson()],
      ];
      for (var i = 0; i < approvals.length; i += _approvalsLot) {
        final end = i + _approvalsLot < approvals.length ? i + _approvalsLot : approvals.length;
        _say({'t': 'amoks', 'to': from, 'a': approvals.sublist(i, end)}, to: from);
      }
    }
    final am = _automod, amv = m['amv'];
    if (am != null && (amv is! int || am.version > amv)) {
      _say({'t': 'automod', 'to': from, 'a': am.toJson()}, to: from);
    }
    final v = m['v'];
    if (roster.sig != null && (v is! int || roster.version > v)) {
      _say({'t': 'roster', 'to': from, 'r': roster.toJson()}, to: from);
    }
  }
}

/// Crypto's [open]: inside [SpaceChat] the word is its own.
Uint8List? _openSealed(List<int> key, List<int> sealed) => open(key, sealed);
