/**
 * Plain text and numbers as every library reads them (`PROTOCOL.md`, `core/src/text.rs`): what is trimmed, which
 * characters are format characters, and which JSON numbers are numbers at all. The same rules in the Rust, Go and Dart
 * libraries, held by `vectors/core.json`, so that no packet reads one way here and another there.
 */

/** The most characters in a message's words, or an edit's. */
export const WORDS_MOST = 4000;
/** The most characters in a name (a message's `n`, a hello's). */
export const NAME_MOST = 64;
/** The largest roster version or epoch. */
export const VERSION_MOST = 2_147_483_647;
/** The largest time (`at`, `ed`): 2^53 − 1, the largest whole number every library holds exactly. */
export const TIME_MOST = 9_007_199_254_740_991;
/** How far after the reader's clock a message or edit may be dated, in milliseconds. */
export const AHEAD_MOST_MS = 5 * 60 * 1000;
/** How many objects and arrays deep a packet may nest. */
export const DEPTH_MOST = 64;
/** How deep a message may: less, so that one in a history never makes the history too deep to read. */
export const MESSAGE_DEPTH_MOST = 48;

/** How many objects and arrays deep `v` nests: a number is 0, `{}` is 1. */
export function depth(v: unknown): number {
  if (v === null || typeof v !== 'object' || v instanceof Number) return 0;
  let most = 0;
  for (const x of Object.values(v)) most = Math.max(most, depth(x));
  return 1 + most;
}

// Every White_Space character is one UTF-16 unit, so a string is looked at unit by unit.
const SPACE = /^\p{White_Space}$/u;
// Escapes alone: the characters themselves would be read as others on a page that doesn't say it is UTF-8.
const FORMAT =
  /^[\u{AD}\u{600}-\u{605}\u{61C}\u{6DD}\u{70F}\u{890}-\u{891}\u{8E2}\u{180E}\u{200B}-\u{200F}\u{202A}-\u{202E}\u{2060}-\u{2064}\u{2066}-\u{206F}\u{FEFF}\u{FFF9}-\u{FFFB}\u{110BD}\u{110CD}\u{13430}-\u{1343F}\u{1BCA0}-\u{1BCA3}\u{1D173}-\u{1D17A}\u{E0001}\u{E0020}-\u{E007F}]$/u;

/**
 * `s` with Unicode white space taken off both ends. Not `String.trim`, which takes U+FEFF for white space and U+0085
 * for none, the other way round from Rust and Go.
 */
export function trim(s: string): string {
  let from = 0;
  let to = s.length;
  while (from < to && SPACE.test(s[from]!)) from++;
  while (to > from && SPACE.test(s[to - 1]!)) to--;
  return s.slice(from, to);
}

/** The first `most` characters of `s` (Unicode scalar values, not UTF-16 units). */
export function first(s: string, most: number): string {
  return s.length <= most ? s : [...s].slice(0, most).join('');
}

/** `s` trimmed and cut at `most` characters. */
export function cut(s: string, most: number): string {
  return first(trim(s), most);
}

/** Whether `c` is one of the format characters every library refuses where they could hide what a link is. */
export function isFormat(c: string): boolean {
  return FORMAT.test(c);
}

/**
 * `v` where it is an integer between `lo` and `hi`; null otherwise. In JSON read with {@link parse} a number written
 * with `.`, `e` or `E` is never one.
 */
export function intIn(v: unknown, lo: number, hi: number): number | null {
  return typeof v === 'number' && Number.isInteger(v) && v >= lo && v <= hi ? v : null;
}

/** `v` where it is a time: an integer from 0 to {@link TIME_MOST}; null otherwise. */
export function timeOf(v: unknown): number | null {
  return intIn(v, 0, TIME_MOST);
}

/** Whether `s` is `n` lowercase hex digits. */
export function isHex(s: unknown, n: number): s is string {
  return typeof s === 'string' && s.length === n && /^[0-9a-f]*$/.test(s);
}

/** Whether `s` is an install's name: 32 lowercase hex digits. */
export function isId(s: unknown): s is string {
  return isHex(s, 32);
}

/**
 * Whether every library writes `v` again as it came, so a signature over it checks out in all of them: whole numbers of
 * {@link TIME_MOST} at most either way, and no key that is itself a whole number (JavaScript puts those first).
 */
export function sameEverywhere(v: unknown): boolean {
  if (v === null || typeof v === 'string' || typeof v === 'boolean') return true;
  if (typeof v === 'number') return Number.isSafeInteger(v);
  if (Array.isArray(v)) return v.every(sameEverywhere);
  // A number that came as `1.0` is an object of its own here.
  if (typeof v !== 'object' || v instanceof Number) return false;
  return Object.entries(v).every(([k, x]) => !isIndex(k) && sameEverywhere(x));
}

/** Whether a key is a whole number as JavaScript counts them: digits, none of them a needless 0 in front. */
export function isIndex(k: string): boolean {
  return /^(?:0|[1-9][0-9]*)$/.test(k);
}
