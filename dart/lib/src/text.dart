/// Plain text and numbers as every library reads them (`PROTOCOL.md`, `core/src/text.rs`): what is trimmed, which
/// characters are format characters, and which JSON numbers are numbers at all. The same rules in the Rust, TypeScript
/// and Go libraries, held by `vectors/core.json`, so that no packet reads one way here and another there.
library;

/// The most characters in a message's words, or an edit's.
const wordsMost = 4000;

/// The most characters in a name (a message's `n`, a hello's).
const nameMost = 64;

/// The largest roster version or epoch.
const versionMost = 2147483647;

/// The largest time (`at`, `ed`): 2^53 − 1, the largest whole number every library holds exactly.
const timeMost = 9007199254740991;

/// How far after the reader's clock a message or edit may be dated, in milliseconds.
const aheadMostMs = 5 * 60 * 1000;

/// How many objects and lists deep a packet may nest.
const depthMost = 64;

/// How deep a message may: less, so that one in a history never makes the history too deep to read.
const messageDepthMost = 48;

/// How many objects and lists deep [v] nests: a number is 0, `{}` is 1.
int depthOf(Object? v) {
  final inside = switch (v) { Map<Object?, Object?> m => m.values, List<Object?> l => l, _ => null };
  if (inside == null) return 0;
  var most = 0;
  for (final x in inside) {
    final d = depthOf(x);
    if (d > most) most = d;
  }
  return most + 1;
}

/// Whether the code point [c] is Unicode `White_Space`. Dart's own [String.trim] also takes off U+FEFF, which is not.
bool isWhiteSpace(int c) =>
    (c >= 0x09 && c <= 0x0D) ||
    c == 0x20 ||
    c == 0x85 ||
    c == 0xA0 ||
    c == 0x1680 ||
    (c >= 0x2000 && c <= 0x200A) ||
    c == 0x2028 ||
    c == 0x2029 ||
    c == 0x202F ||
    c == 0x205F ||
    c == 0x3000;

/// Whether the code point [c] is a control character.
bool isControl(int c) => c < 0x20 || (c >= 0x7F && c <= 0x9F);

/// Whether the code point [c] is one of the format characters every library refuses where they could hide what a link
/// is.
bool isFormat(int c) =>
    c == 0x00AD ||
    (c >= 0x0600 && c <= 0x0605) ||
    c == 0x061C ||
    c == 0x06DD ||
    c == 0x070F ||
    (c >= 0x0890 && c <= 0x0891) ||
    c == 0x08E2 ||
    c == 0x180E ||
    (c >= 0x200B && c <= 0x200F) ||
    (c >= 0x202A && c <= 0x202E) ||
    (c >= 0x2060 && c <= 0x2064) ||
    (c >= 0x2066 && c <= 0x206F) ||
    c == 0xFEFF ||
    (c >= 0xFFF9 && c <= 0xFFFB) ||
    c == 0x110BD ||
    c == 0x110CD ||
    (c >= 0x13430 && c <= 0x1343F) ||
    (c >= 0x1BCA0 && c <= 0x1BCA3) ||
    (c >= 0x1D173 && c <= 0x1D17A) ||
    c == 0xE0001 ||
    (c >= 0xE0020 && c <= 0xE007F);

/// [s] with Unicode white space taken off both ends.
String trimText(String s) {
  // Every white space character is one code unit.
  var from = 0, to = s.length;
  while (from < to && isWhiteSpace(s.codeUnitAt(from))) {
    from++;
  }
  while (to > from && isWhiteSpace(s.codeUnitAt(to - 1))) {
    to--;
  }
  return s.substring(from, to);
}

/// [s] trimmed and cut at [most] characters (Unicode scalar values). Half of a surrogate pair, which is no character
/// and which no other library can read, becomes U+FFFD.
String cutText(String s, int most) => String.fromCharCodes(
      trimText(s).runes.take(most).map((c) => c >= 0xD800 && c <= 0xDFFF ? 0xFFFD : c),
    );

/// [v] where it is an integer between [lo] and [hi]; null where it isn't. JSON read with `readJson` gives an `int` only
/// for a number written as one, in a browser too.
int? intIn(Object? v, int lo, int hi) => v is int && v >= lo && v <= hi ? v : null;

/// [v] where it is a time: an integer from 0 to [timeMost].
int? timeOf(Object? v) => intIn(v, 0, timeMost);

/// Whether [s] is [n] lowercase hex digits.
bool isHex(String s, int n) {
  if (s.length != n) return false;
  for (final c in s.codeUnits) {
    if (!((c >= 0x30 && c <= 0x39) || (c >= 0x61 && c <= 0x66))) return false;
  }
  return true;
}

/// Whether [s] is an install's name: 32 lowercase hex digits.
bool isId(String s) => isHex(s, 32);

/// Whether every library writes [v] (read with `readJson`) again as it came, so a signature over it checks out in all of
/// them: whole numbers of [timeMost] at most either way, and no key that is itself a whole number (JavaScript puts those
/// first).
bool sameEverywhere(Object? v) => switch (v) {
      null || bool() || String() => true,
      int() => v >= -timeMost && v <= timeMost,
      List() => v.every(sameEverywhere),
      Map<String, Object?>() => v.entries.every((e) => !isIndex(e.key) && sameEverywhere(e.value)),
      _ => false,
    };

/// Whether a key is a whole number as JavaScript counts them: digits, none of them a needless 0 in front.
bool isIndex(String k) => RegExp(r'^(?:0|[1-9][0-9]*)$').hasMatch(k);
