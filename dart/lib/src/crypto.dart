/// The cryptography every part of Uplink stands on, byte for byte as the app does it (`lib/net/crypto.dart`) and as
/// the Rust core does (`core/src/crypto.rs`): P-256 key pairs, the name an install is known by, ECDSA signatures as 64
/// raw bytes, keys made from keys with HMAC-SHA256, and sealing with AES-256-GCM.
library;

import 'dart:convert';
import 'dart:math';
import 'dart:typed_data';

import 'package:pointycastle/export.dart';

final ECDomainParameters _curve = ECCurve_secp256r1();
final Uint8List _aad = utf8Bytes('ghost-net-v1');

final SecureRandom _random = () {
  final seed = Random.secure();
  return FortunaRandom()..seed(KeyParameter(Uint8List.fromList(List.generate(32, (_) => seed.nextInt(256)))));
}();

/// A string's UTF-8 bytes.
Uint8List utf8Bytes(String s) => Uint8List.fromList(utf8.encode(s));

/// Bytes as lowercase hex.
String toHex(List<int> bytes) {
  final out = StringBuffer();
  for (final b in bytes) {
    out.write((b & 0xff).toRadixString(16).padLeft(2, '0'));
  }
  return out.toString();
}

/// Hex as bytes; throws [FormatException] on anything that isn't an even run of hex digits.
Uint8List fromHex(String h) {
  if (h.length.isOdd || !RegExp(r'^[0-9a-fA-F]*$').hasMatch(h)) throw const FormatException('not hex');
  final out = Uint8List(h.length ~/ 2);
  for (var i = 0; i < out.length; i++) {
    out[i] = int.parse(h.substring(i * 2, i * 2 + 2), radix: 16);
  }
  return out;
}

/// Bytes laid end to end.
Uint8List concatBytes(List<List<int>> parts) {
  final out = BytesBuilder(copy: false);
  for (final p in parts) {
    out.add(p);
  }
  return out.toBytes();
}

Uint8List _fixed(BigInt n) => fromHex(n.toRadixString(16).padLeft(64, '0'));
BigInt _big(List<int> b) => BigInt.parse(toHex(b), radix: 16);

/// An install's key pair on P-256: who it is to everyone it talks to.
class Keys {
  Keys._(this._private, this.public);

  final ECPrivateKey _private;

  /// The public half: 33 bytes, compressed (02 or 03, then x).
  final Uint8List public;

  /// A new key pair.
  factory Keys.generate() {
    final gen = ECKeyGenerator()..init(ParametersWithRandom(ECKeyGeneratorParameters(_curve), _random));
    final pair = gen.generateKeyPair();
    return Keys._(pair.privateKey, pair.publicKey.Q!.getEncoded(true));
  }

  /// The pair whose private half is these 32 bytes.
  factory Keys.fromScalar(List<int> scalar) {
    final d = scalar.length == 32 ? _big(scalar) : BigInt.zero;
    if (d == BigInt.zero || d >= _curve.n) throw ArgumentError('not a key');
    return Keys._(ECPrivateKey(d, _curve), (_curve.G * d)!.getEncoded(true));
  }

  /// The pair whose private half is these 64 hex digits.
  factory Keys.fromHex(String scalar) {
    try {
      return Keys.fromScalar(fromHex(scalar));
    } on FormatException {
      throw ArgumentError('not a key');
    }
  }

  /// The private half's 32 bytes: keep them somewhere safe.
  Uint8List get scalar => _fixed(_private.d!);

  /// The private half as 64 hex digits.
  String get scalarHex => toHex(scalar);

  /// The public half as 66 hex digits.
  String get publicHex => toHex(public);

  /// The name the others know this install by ([idOf]).
  String get id => idOf(public);

  /// A signature over [message] (bytes, or a string's UTF-8), hashed with SHA-256: r then s, 64 bytes. Deterministic
  /// (RFC 6979), so the app, the Rust core and every library sign the same bytes the same way.
  Uint8List sign(Object message) {
    final signer = ECDSASigner(SHA256Digest(), HMac(SHA256Digest(), 64))
      ..init(true, PrivateKeyParameter<ECPrivateKey>(_private));
    final sig = signer.generateSignature(_bytesOf(message)) as ECSignature;
    return concatBytes([_fixed(sig.r), _fixed(sig.s)]);
  }

  /// Plain ECDH: the 32-byte x of this pair's private half times [theirs] (33 bytes, compressed).
  Uint8List agree(List<int> theirs) {
    final point = _point(theirs);
    if (point == null) throw ArgumentError('not a public key');
    final s = (ECDHBasicAgreement()..init(_private)).calculateAgreement(ECPublicKey(point, _curve));
    return _fixed(s);
  }

  @override
  String toString() => 'Keys($id)';
}

ECPoint? _point(List<int> key) {
  if (key.length != 33 || (key[0] != 2 && key[0] != 3)) return null;
  try {
    final p = _curve.curve.decodePoint(key);
    return p == null || p.isInfinity ? null : p;
  } catch (_) {
    return null;
  }
}

Uint8List _bytesOf(Object m) => switch (m) {
      String s => utf8Bytes(s),
      Uint8List b => b,
      List<int> b => Uint8List.fromList(b),
      _ => throw ArgumentError('bytes or a string'),
    };

/// Whether [signature] (64 bytes, r then s) is the holder of [publicKey]'s (33 bytes) over [message].
bool verify(List<int> publicKey, Object message, List<int> signature) {
  if (signature.length != 64) return false;
  final point = _point(publicKey);
  if (point == null) return false;
  try {
    final v = ECDSASigner(SHA256Digest())..init(false, PublicKeyParameter<ECPublicKey>(ECPublicKey(point, _curve)));
    return v.verifySignature(
      _bytesOf(message),
      ECSignature(_big(signature.sublist(0, 32)), _big(signature.sublist(32))),
    );
  } catch (_) {
    return false;
  }
}

/// SHA-256.
Uint8List sha256(List<int> data) => SHA256Digest().process(Uint8List.fromList(data));

/// HMAC-SHA256 of [data] under [key].
Uint8List hmac(List<int> key, List<int> data) =>
    (HMac(SHA256Digest(), 64)..init(KeyParameter(Uint8List.fromList(key)))).process(Uint8List.fromList(data));

/// The name an install is known by: the first 16 bytes of the SHA-256 of its public key, as 32 lowercase hex digits.
String idOf(List<int> publicKey) => toHex(sha256(publicKey).sublist(0, 16));

/// HKDF-SHA256 (RFC 5869) for one 32-byte key.
Uint8List hkdf(List<int> salt, List<int> ikm, List<int> info) => hmac(hmac(salt, ikm), [...info, 1]);

/// A key for one purpose made from another: HMAC-SHA256 under [key] of `ghost-net <label>` and a byte 1. The same
/// words on both ends give the same key, and none gives away another.
Uint8List derive(List<int> key, String label) => hmac(key, [...utf8.encode('ghost-net $label'), 1]);

/// [n] random bytes.
Uint8List randomBytes(int n) => _random.nextBytes(n);

/// [clear] (bytes, or a string's UTF-8) sealed with [key] (32 bytes): twelve random bytes, then AES-256-GCM's output
/// and its 16-byte tag.
Uint8List seal(List<int> key, Object clear) => sealWithNonce(key, randomBytes(12), clear);

/// [seal] with a nonce of the caller's: for test vectors only. Never use one nonce twice under a key.
Uint8List sealWithNonce(List<int> key, List<int> nonce, Object clear) {
  if (key.length != 32) throw ArgumentError('a 32-byte key');
  if (nonce.length != 12) throw ArgumentError('a 12-byte nonce');
  final gcm = GCMBlockCipher(AESEngine())
    ..init(true, AEADParameters(KeyParameter(Uint8List.fromList(key)), 128, Uint8List.fromList(nonce), _aad));
  return concatBytes([nonce, gcm.process(_bytesOf(clear))]);
}

/// What was sealed, or null when [sealed] was changed, cut short or made under another key.
Uint8List? open(List<int> key, List<int> sealed) {
  if (sealed.length < 12 + 16 || key.length != 32) return null;
  try {
    final gcm = GCMBlockCipher(AESEngine())
      ..init(
        false,
        AEADParameters(KeyParameter(Uint8List.fromList(key)), 128, Uint8List.fromList(sealed.sublist(0, 12)), _aad),
      );
    return gcm.process(Uint8List.fromList(sealed.sublist(12)));
  } catch (_) {
    return null;
  }
}

int _compareBytes(List<int> a, List<int> b) {
  for (var i = 0; i < a.length && i < b.length; i++) {
    if (a[i] != b[i]) return a[i] - b[i];
  }
  return a.length - b.length;
}

/// The key two installs both arrive at, as the app makes it: ECDH, then HKDF-SHA256 salted with both public keys, the
/// lower first, with info `ghost-messaging e2e v1`.
Uint8List conversationKey(Keys mine, List<int> theirs) {
  final shared = mine.agree(theirs);
  final a = mine.public;
  final salt = _compareBytes(a, theirs) <= 0 ? concatBytes([a, theirs]) : concatBytes([theirs, a]);
  return hkdf(salt, shared, utf8.encode('ghost-messaging e2e v1'));
}
