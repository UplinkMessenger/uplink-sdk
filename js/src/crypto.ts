/**
 * The cryptography every part of Uplink stands on, byte for byte as the app does it (`lib/net/crypto.dart`) and as
 * the Rust core does (`core/src/crypto.rs`): P-256 key pairs, the name an install is known by, ECDSA signatures as 64
 * raw bytes, keys made from keys with HMAC-SHA256, and sealing with AES-256-GCM.
 */
import { p256 } from '@noble/curves/nist.js';
import { sha256 as nobleSha256 } from '@noble/hashes/sha2.js';
import { hmac as nobleHmac } from '@noble/hashes/hmac.js';
import { bytesToHex, hexToBytes, randomBytes as nobleRandom } from '@noble/hashes/utils.js';
import { gcm } from '@noble/ciphers/aes.js';

/** What every sealed packet is bound to (GCM's additional data). */
const AAD = utf8('ghost-net-v1');

/** A string's UTF-8 bytes. */
export function utf8(s: string): Uint8Array {
  return new TextEncoder().encode(s);
}

/** Bytes as lowercase hex. */
export function toHex(b: Uint8Array): string {
  return bytesToHex(b);
}

/** Hex as bytes; throws on anything that isn't an even run of hex digits. */
export function fromHex(h: string): Uint8Array {
  // Checked here first: some engines' own hex reader, which the library below hands the string to where there is one,
  // takes a run of other letters for hex digits at some lengths (Node 25: 64 of U+0661 read as "aa…").
  if (typeof h !== 'string' || h.length % 2 !== 0 || !/^[0-9a-fA-F]*$/.test(h)) throw new Error('not hex');
  return hexToBytes(h);
}

/** Bytes laid end to end. */
export function concat(...parts: Uint8Array[]): Uint8Array {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

/** An install's key pair on P-256: who it is to everyone it talks to. */
export class Keys {
  readonly #secret: Uint8Array;
  /** The public half: 33 bytes, compressed (02 or 03, then x). */
  readonly public: Uint8Array;

  private constructor(secret: Uint8Array) {
    this.#secret = secret;
    this.public = p256.getPublicKey(secret, true);
  }

  /** A new key pair. */
  static generate(): Keys {
    return new Keys(p256.utils.randomPrivateKey());
  }

  /** The pair whose private half is these 32 bytes. */
  static fromScalar(scalar: Uint8Array): Keys {
    if (scalar.length !== 32 || !p256.utils.isValidPrivateKey(scalar)) throw new Error('not a key');
    return new Keys(Uint8Array.from(scalar));
  }

  /** The pair whose private half is these 64 hex digits. */
  static fromHex(scalar: string): Keys {
    let b: Uint8Array;
    try {
      b = fromHex(scalar);
    } catch {
      throw new Error('not a key');
    }
    return Keys.fromScalar(b);
  }

  /** The private half's 32 bytes: keep them somewhere safe. */
  get scalar(): Uint8Array {
    return Uint8Array.from(this.#secret);
  }

  /** The private half as 64 hex digits. */
  get scalarHex(): string {
    return toHex(this.#secret);
  }

  /** The public half as 66 hex digits. */
  get publicHex(): string {
    return toHex(this.public);
  }

  /** The name the others know this install by ({@link idOf}). */
  get id(): string {
    return idOf(this.public);
  }

  /** A signature over `message` (hashed with SHA-256): r then s, 64 bytes. Deterministic (RFC 6979). */
  sign(message: Uint8Array | string): Uint8Array {
    const m = typeof message === 'string' ? utf8(message) : message;
    return p256.sign(nobleSha256(m), this.#secret, { lowS: false }).toCompactRawBytes();
  }

  /** Plain ECDH: the 32-byte x of this pair's private half times `theirs` (33 bytes, compressed). */
  agree(theirs: Uint8Array): Uint8Array {
    // Compressed and nothing else, as the Go and Dart libraries read it: one key has one spelling.
    if (theirs.length !== 33) throw new Error('not a key');
    return p256.getSharedSecret(this.#secret, theirs, true).slice(1);
  }

  toString(): string {
    return `Keys(${this.id})`;
  }
}

/** Whether `signature` (64 bytes, r then s) is the holder of `publicKey`'s (33 bytes) over `message`. */
export function verify(publicKey: Uint8Array, message: Uint8Array | string, signature: Uint8Array): boolean {
  if (publicKey.length !== 33 || signature.length !== 64) return false;
  const m = typeof message === 'string' ? utf8(message) : message;
  try {
    return p256.verify(signature, nobleSha256(m), publicKey, { lowS: false, format: 'compact' });
  } catch {
    return false;
  }
}

/** SHA-256. */
export function sha256(data: Uint8Array): Uint8Array {
  return nobleSha256(data);
}

/** HMAC-SHA256 of `data` under `key`. */
export function hmac(key: Uint8Array, data: Uint8Array): Uint8Array {
  return nobleHmac(nobleSha256, key, data);
}

/** The name an install is known by: the first 16 bytes of the SHA-256 of its public key, as 32 lowercase hex digits. */
export function idOf(publicKey: Uint8Array): string {
  return toHex(sha256(publicKey).slice(0, 16));
}

/** HKDF-SHA256 (RFC 5869) for one 32-byte key. */
export function hkdf(salt: Uint8Array, ikm: Uint8Array, info: Uint8Array): Uint8Array {
  return hmac(hmac(salt, ikm), concat(info, Uint8Array.of(1)));
}

/**
 * A key for one purpose made from another: HMAC-SHA256 under `key` of `ghost-net <label>` and a byte 1. The same
 * words on both ends give the same key, and none gives away another.
 */
export function derive(key: Uint8Array, label: string): Uint8Array {
  return hmac(key, concat(utf8(`ghost-net ${label}`), Uint8Array.of(1)));
}

/** `n` random bytes from the system. */
export function randomBytes(n: number): Uint8Array {
  return nobleRandom(n);
}

/** `clear` sealed with `key` (32 bytes): twelve random bytes, then AES-256-GCM's output and its 16-byte tag. */
export function seal(key: Uint8Array, clear: Uint8Array | string): Uint8Array {
  return sealWithNonce(key, randomBytes(12), clear);
}

/** {@link seal} with a nonce of the caller's: for test vectors only. Never use one nonce twice under a key. */
export function sealWithNonce(key: Uint8Array, nonce: Uint8Array, clear: Uint8Array | string): Uint8Array {
  if (key.length !== 32) throw new Error('a 32-byte key');
  if (nonce.length !== 12) throw new Error('a 12-byte nonce');
  const c = typeof clear === 'string' ? utf8(clear) : clear;
  return concat(nonce, gcm(key, nonce, AAD).encrypt(c));
}

/** What was sealed, or `null` when `sealed` was changed, cut short or made under another key. */
export function open(key: Uint8Array, sealed: Uint8Array): Uint8Array | null {
  if (sealed.length < 12 + 16 || key.length !== 32) return null;
  try {
    return gcm(key, sealed.slice(0, 12), AAD).decrypt(sealed.slice(12));
  } catch {
    return null;
  }
}

/** Bytes compared as the Rust core and the app do: byte by byte, then the shorter first. */
function compareBytes(a: Uint8Array, b: Uint8Array): number {
  const n = Math.min(a.length, b.length);
  for (let i = 0; i < n; i++) if (a[i] !== b[i]) return a[i]! - b[i]!;
  return a.length - b.length;
}

/**
 * The key two installs both arrive at, as the app makes it: ECDH, then HKDF-SHA256 salted with both public keys, the
 * lower first, with info `ghost-messaging e2e v1`.
 */
export function conversationKey(mine: Keys, theirs: Uint8Array): Uint8Array {
  const shared = mine.agree(theirs);
  const a = mine.public;
  const salt = compareBytes(a, theirs) <= 0 ? concat(a, theirs) : concat(theirs, a);
  return hkdf(salt, shared, utf8('ghost-messaging e2e v1'));
}
