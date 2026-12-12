/// How many are kept in all: as many packets as the relay keeps of a room, so what it hands a newcomer all fits.
const refusedMost = 5000;

/// Deletions of messages here by who had no right to them by the roster held, kept to be judged by the next: a newcomer
/// may hear a moderator's before the roster that names them one. Kept by who the hub says sent them. Where there are too
/// many, the sender with the most here loses their oldest, so one deletion outlasts any number from a few others. (By the
/// sender, not the key one is signed with: a new key costs nothing, a connection something.)
class Refused {
  /// By sender, oldest first, to whether signed.
  final _of = <String, Map<({String by, String id}), bool>>{};
  var _size = 0;

  int get length => _size;

  /// Keeps the deletion of [id] by [by], sent by [from].
  void add(String from, String by, String id, bool signed) {
    final own = _of.putIfAbsent(from, () => {});
    final key = (by: by, id: id);
    final was = own.remove(key);
    if (was == null) _size++;
    own[key] = signed || (was ?? false);
    if (_size <= refusedMost) return;
    var name = from, most = own;
    for (final MapEntry(key: n, value: x) in _of.entries) {
      if (x.length > most.length || (x.length == most.length && name != from && n.compareTo(name) < 0)) {
        (name, most) = (n, x);
      }
    }
    most.remove(most.keys.first);
    _size--;
    if (most.isEmpty) _of.remove(name);
  }

  /// Asks [done] of each whether it is done with, and keeps the others.
  void judge(bool Function(String by, String id, bool signed) done) {
    _of.removeWhere((_, own) {
      own.removeWhere((key, signed) {
        final gone = done(key.by, key.id, signed);
        if (gone) _size--;
        return gone;
      });
      return own.isEmpty;
    });
  }
}
