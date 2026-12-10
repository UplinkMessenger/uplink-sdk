/**
 * JSON written with its keys in a known order, as a signature over it needs. A `Map` is written as an object in the
 * Map's own order: a plain object's string keys that look like numbers would otherwise be moved to the front.
 */
export function stringify(v: unknown): string {
  if (v instanceof Map) {
    const parts: string[] = [];
    for (const [k, x] of v) if (x !== undefined) parts.push(`${JSON.stringify(String(k))}:${stringify(x)}`);
    return `{${parts.join(',')}}`;
  }
  if (Array.isArray(v)) return `[${v.map((x) => (x === undefined ? 'null' : stringify(x))).join(',')}]`;
  if (v !== null && typeof v === 'object') {
    const parts: string[] = [];
    for (const [k, x] of Object.entries(v)) if (x !== undefined) parts.push(`${JSON.stringify(k)}:${stringify(x)}`);
    return `{${parts.join(',')}}`;
  }
  return JSON.stringify(v ?? null);
}

/** A Map of `o`'s entries with the keys sorted (by UTF-16 code unit, as Dart's and JavaScript's sort do). */
export function sortedMap<T>(o: Map<string, T> | Record<string, T>): Map<string, T> {
  const entries = o instanceof Map ? [...o.entries()] : Object.entries(o);
  entries.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  return new Map(entries);
}
