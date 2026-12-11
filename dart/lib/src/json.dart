/// JSON as every library reads it (`PROTOCOL.md`, "JSON" and "Numbers"): RFC 8259 and nothing else, with a number
/// written with `.`, `e` or `E`, and `-0`, never an integer. `dart:convert` can't say that in a browser, where `1.0` and `1` are one value, so
/// packets and rosters are read with this.
library;

import 'text.dart';

/// Whether an `int` and a `double` are one thing here, as they are compiled to JavaScript.
const _oneNumber = identical(0, 0.0);

/// A number written with `.`, `e` or `E` (or `-0`) whose value is whole, where this is compiled to JavaScript: there a plain
/// `1.0` would be an `int`. Everywhere else such a number is a `double`, and this is not used.
final class JsonFloat {
  const JsonFloat(this.value);
  final double value;

  /// As `jsonEncode` writes it.
  Object toJson() => value;

  @override
  String toString() => '$value';
}

/// Reads [text], as `jsonDecode` does (maps are `Map<String, Object?>`, the last of two values under one key is kept),
/// but strictly: throws [FormatException] on anything RFC 8259 doesn't allow, on lists and objects more than
/// [depthMost] deep, on half a surrogate pair, and on a number too large for a `double`.
Object? readJson(String text) {
  final r = _Reader(text);
  r.space();
  final v = r.value(0);
  r.space();
  if (r.at != text.length) r.fail('more after the end');
  return v;
}

/// [v], read with [readJson], with plain numbers for every [JsonFloat]: for handing to an app.
Object? plainJson(Object? v) {
  if (!_oneNumber) return v;
  return switch (v) {
    JsonFloat f => f.value,
    List<Object?> l => [for (final x in l) plainJson(x)],
    Map<String, Object?> m => <String, Object?>{for (final e in m.entries) e.key: plainJson(e.value)},
    _ => v,
  };
}

class _Reader {
  _Reader(this.s);
  final String s;
  int at = 0;

  Never fail(String why) => throw FormatException(why, s, at);

  /// The code unit here, -1 at the end.
  int get c => at < s.length ? s.codeUnitAt(at) : -1;

  void space() {
    while (c == 0x20 || c == 0x0A || c == 0x0D || c == 0x09) {
      at++;
    }
  }

  Object? value(int depth) {
    switch (c) {
      case 0x7B: // {
        return object(depth + 1);
      case 0x5B: // [
        return list(depth + 1);
      case 0x22: // "
        return string();
      case 0x74: // t
        return word('true', true);
      case 0x66: // f
        return word('false', false);
      case 0x6E: // n
        return word('null', null);
      default:
        return number();
    }
  }

  Object? word(String w, Object? v) {
    if (!s.startsWith(w, at)) fail('not JSON');
    at += w.length;
    return v;
  }

  Map<String, Object?> object(int depth) {
    if (depth > depthMost) fail('too deep');
    final out = <String, Object?>{};
    at++;
    space();
    if (c == 0x7D) {
      at++;
      return out;
    }
    while (true) {
      if (c != 0x22) fail('a key is a string');
      final key = string();
      space();
      if (c != 0x3A) fail('no colon');
      at++;
      space();
      out[key] = value(depth);
      space();
      if (c == 0x7D) {
        at++;
        return out;
      }
      if (c != 0x2C) fail('no comma');
      at++;
      space();
    }
  }

  List<Object?> list(int depth) {
    if (depth > depthMost) fail('too deep');
    final out = <Object?>[];
    at++;
    space();
    if (c == 0x5D) {
      at++;
      return out;
    }
    while (true) {
      out.add(value(depth));
      space();
      if (c == 0x5D) {
        at++;
        return out;
      }
      if (c != 0x2C) fail('no comma');
      at++;
      space();
    }
  }

  String string() {
    at++;
    final out = StringBuffer();
    var from = at;
    while (true) {
      final u = c;
      if (u < 0x20) fail(u < 0 ? 'a string without an end' : 'a control character in a string');
      if (u == 0x22) {
        out.write(s.substring(from, at));
        at++;
        return out.toString();
      }
      if (u == 0x5C) {
        out.write(s.substring(from, at));
        at++;
        out.write(escape());
        from = at;
      } else if (u >= 0xD800 && u <= 0xDFFF) {
        at++;
        if (u >= 0xDC00 || c < 0xDC00 || c > 0xDFFF) fail('half a surrogate pair');
        at++;
      } else {
        at++;
      }
    }
  }

  String escape() {
    final u = c;
    at++;
    switch (u) {
      case 0x22 || 0x5C || 0x2F: // " \ /
        return String.fromCharCode(u);
      case 0x62: // b
        return '\b';
      case 0x66: // f
        return '\f';
      case 0x6E: // n
        return '\n';
      case 0x72: // r
        return '\r';
      case 0x74: // t
        return '\t';
      case 0x75: // u
        final a = hex4();
        if (a < 0xD800 || a > 0xDFFF) return String.fromCharCode(a);
        if (a >= 0xDC00 || !s.startsWith(r'\u', at)) fail('half a surrogate pair');
        at += 2;
        final b = hex4();
        if (b < 0xDC00 || b > 0xDFFF) fail('half a surrogate pair');
        return String.fromCharCodes([a, b]);
      default:
        fail('no such escape');
    }
  }

  int hex4() {
    var n = 0;
    for (var i = 0; i < 4; i++) {
      final u = c;
      final d = u >= 0x30 && u <= 0x39
          ? u - 0x30
          : u >= 0x41 && u <= 0x46
              ? u - 0x37
              : u >= 0x61 && u <= 0x66
                  ? u - 0x57
                  : fail('not four hex digits');
      n = n * 16 + d;
      at++;
    }
    return n;
  }

  void digits() {
    if (c < 0x30 || c > 0x39) fail('not JSON');
    while (c >= 0x30 && c <= 0x39) {
      at++;
    }
  }

  Object number() {
    final from = at;
    if (c == 0x2D) at++;
    if (c == 0x30) {
      at++;
    } else {
      digits();
    }
    // `-0` is no integer.
    var whole = s.substring(from, at) != '-0';
    if (c == 0x2E) {
      whole = false;
      at++;
      digits();
    }
    if (c == 0x65 || c == 0x45) {
      whole = false;
      at++;
      if (c == 0x2B || c == 0x2D) at++;
      digits();
    }
    final text = s.substring(from, at);
    if (whole) {
      // Past 64 bits a double, as jsonDecode gives; in a browser every number past 2^53 is rounded, and intIn's bounds
      // refuse it all the same.
      final n = int.tryParse(text);
      if (n != null && n.isFinite) return n;
    }
    final d = double.parse(text);
    if (!d.isFinite) fail('a number too large');
    return _oneNumber && !whole && d == d.truncateToDouble() ? JsonFloat(d) : d;
  }
}
