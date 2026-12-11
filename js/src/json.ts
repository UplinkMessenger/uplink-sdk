/**
 * JSON as signatures need it: read strictly, as the Rust core's reader does ({@link parse}), and written with its keys
 * in a known order ({@link stringify}).
 */

import { DEPTH_MOST } from './text.ts';

/** Whether `v` is a JSON object as read here: not an array, and not a number boxed by {@link parse}. */
export function isObject(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v) && !(v instanceof Number);
}

// A run of characters that stand for themselves in a string; a number; what may stand between two values.
const PLAIN = /[^"\\\u0000-\u001f]*/y;
const NUMBER = /-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/y;
const GAP = /[ \t\n\r]*/y;
const HEX4 = /^[0-9a-fA-F]{4}$/;
const LONE_HALF = /\p{Surrogate}/u;
const ESCAPES: Record<string, string> = { '"': '"', '\\': '\\', '/': '/', b: '\b', f: '\f', n: '\n', r: '\r', t: '\t' };

/**
 * The value `text` is in JSON (RFC 8259), as `JSON.parse` gives it but for one thing: **a whole number written with
 * `.`, `e` or `E` (`1.0`, `1e0`), or as `-0`, comes back as a `Number` object, not a number.** `JSON.parse` reads `1.0`
 * and `1` as the same, where the other libraries don't, and a roster or a message would be read here and refused there.
 * The object fails `typeof v === 'number'` and `Number.isInteger(v)`, counts as its number in arithmetic, and is
 * written by `JSON.stringify` as the number and by {@link stringify} with its `.0`. A number that isn't whole (`1.5`)
 * is a plain number.
 *
 * Throws on anything else than one JSON value, on one nested deeper than {@link DEPTH_MOST}, on a number too large for
 * a double, and on half a surrogate pair (which is no character, and can't be said in UTF-8).
 */
export function parse(text: string): unknown {
  let at = 0;
  const no = (): never => {
    throw new SyntaxError(`not JSON, at ${at}`);
  };
  const run = (re: RegExp): string => {
    re.lastIndex = at;
    const m = re.exec(text);
    if (!m) return no();
    at += m[0].length;
    return m[0];
  };
  const string = (): string => {
    if (text[at] !== '"') no();
    at++;
    let out = '';
    for (;;) {
      out += run(PLAIN);
      const c = text[at];
      if (c === '"') {
        at++;
        return out;
      }
      if (c !== '\\') no();
      const e = text[at + 1] ?? '';
      if (e === 'u') {
        const hex = text.slice(at + 2, at + 6);
        if (!HEX4.test(hex)) no();
        out += String.fromCharCode(parseInt(hex, 16));
        at += 6;
      } else {
        const is = Object.hasOwn(ESCAPES, e) ? ESCAPES[e]! : no();
        out += is;
        at += 2;
      }
    }
  };
  const whole = (): string => {
    const s = string();
    return LONE_HALF.test(s) ? no() : s;
  };
  const value = (depth: number): unknown => {
    run(GAP);
    const c = text[at];
    if (c === '"') return whole();
    if (c === '{' || c === '[') {
      if (depth >= DEPTH_MOST) no();
      at++;
      return c === '{' ? object(depth + 1) : array(depth + 1);
    }
    for (const [word, v] of WORDS)
      if (text.startsWith(word, at)) {
        at += word.length;
        return v;
      }
    const written = run(NUMBER);
    const n = Number(written);
    if (!Number.isFinite(n)) no();
    return Number.isInteger(n) && (/[.eE]/.test(written) || Object.is(n, -0)) ? new Number(n) : n;
  };
  const object = (depth: number): Record<string, unknown> => {
    const o: Record<string, unknown> = {};
    run(GAP);
    if (text[at] === '}') {
      at++;
      return o;
    }
    for (;;) {
      run(GAP);
      const key = whole();
      run(GAP);
      if (text[at] !== ':') no();
      at++;
      const v = value(depth);
      // Set outright, as JSON.parse does: `__proto__` is a key like any other.
      if (key === '__proto__') Object.defineProperty(o, key, { value: v, enumerable: true, configurable: true, writable: true });
      else o[key] = v;
      run(GAP);
      const c = text[at];
      if (c !== ',' && c !== '}') no();
      at++;
      if (c === '}') return o;
    }
  };
  const array = (depth: number): unknown[] => {
    const a: unknown[] = [];
    run(GAP);
    if (text[at] === ']') {
      at++;
      return a;
    }
    for (;;) {
      a.push(value(depth));
      run(GAP);
      const c = text[at];
      if (c !== ',' && c !== ']') no();
      at++;
      if (c === ']') return a;
    }
  };
  const v = value(0);
  run(GAP);
  return at === text.length ? v : no();
}

const WORDS: readonly (readonly [string, unknown])[] = [['true', true], ['false', false], ['null', null]];

/** A string as JSON. Half a surrogate pair is written as U+FFFD: no library reads a packet with one in it. */
function quoted(s: string): string {
  return JSON.stringify(s.replace(/\p{Surrogate}/gu, '�'));
}

/** A whole number that came with a `.` or an exponent ({@link parse}), as the Rust core writes it again: `1.0`, `1e16`. */
function boxed(n: number): string {
  if (Object.is(n, -0)) return '-0.0';
  return Math.abs(n) < 1e16 ? `${n}.0` : n.toExponential().replace('+', '');
}

/**
 * JSON written with its keys in a known order, as a signature over it needs. A `Map` is written as an object in the
 * Map's own order: a plain object's string keys that look like numbers would otherwise be moved to the front.
 */
export function stringify(v: unknown): string {
  if (v instanceof Map) {
    const parts: string[] = [];
    for (const [k, x] of v) if (x !== undefined) parts.push(`${quoted(String(k))}:${stringify(x)}`);
    return `{${parts.join(',')}}`;
  }
  if (Array.isArray(v)) return `[${v.map((x) => (x === undefined ? 'null' : stringify(x))).join(',')}]`;
  if (v instanceof Number) return boxed(v.valueOf());
  if (v !== null && typeof v === 'object') {
    const parts: string[] = [];
    for (const [k, x] of Object.entries(v)) if (x !== undefined) parts.push(`${quoted(k)}:${stringify(x)}`);
    return `{${parts.join(',')}}`;
  }
  return typeof v === 'string' ? quoted(v) : JSON.stringify(v ?? null);
}

/** A Map of `o`'s entries with the keys sorted (by UTF-16 code unit, as Dart's and JavaScript's sort do). */
export function sortedMap<T>(o: Map<string, T> | Record<string, T>): Map<string, T> {
  const entries = o instanceof Map ? [...o.entries()] : Object.entries(o);
  entries.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  return new Map(entries);
}
