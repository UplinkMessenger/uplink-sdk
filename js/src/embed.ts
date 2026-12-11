/**
 * Embeds (`core/src/embed.rs`): cards in a message, made by an app built on Uplink. A trade, an order, a match, a
 * listing: a title, a few words, facts in a row, a link and buttons, and the app's own data, which its own screens read
 * to open the thing the card is about. A message carries them in `em`, a list of at most {@link EMBEDS_MOST}.
 *
 * Every library and the app read a card the same way, held by `vectors/core.json`:
 *
 * - `k`, its kind: the app's own word for what it is, `[a-z0-9][a-z0-9_.-]{0,31}`; anything else reads as `card`.
 * - `ti` title (120 characters at most), `ds` words (1000), `ft` a footer (120): trimmed, cut where longer.
 * - `u`, the link the card opens, and an action's `u`: `https://` only, 1024 characters at most, no white space, control
 *   or format characters, and no `@` in its host; anything else is left off. Nothing in a card can start another program
 *   on the reader's device, or hide where it goes.
 * - `c`, an accent colour, `#rrggbb` (written in small letters).
 * - `fl`, facts: the first 8 with words in `v` (200), each with a name `n` (40).
 * - `ac`, buttons: the first 3 with a label `l` (40) and a link `u` or an id `id` (`[A-Za-z0-9_.:-]{1,64}`) for the
 *   app to act on.
 * - `d`, the app's own data: a JSON object of 2048 bytes at most, written compactly.
 * - A card with no title, words, facts or link is left off.
 *
 * A message with cards says its words in `w`, and in `x` a line for each card and then the words: what a reader that
 * doesn't know cards (an older build of the app) shows.
 */
import { utf8 } from './crypto.ts';
import { isObject, stringify } from './json.ts';
import { cut, isFormat, trim } from './text.ts';

export const EMBEDS_MOST = 4;
export const EMBED_LIMITS = {
  title: 120,
  description: 1000,
  footer: 120,
  fieldName: 40,
  fieldValue: 200,
  label: 40,
  link: 1024,
  fields: 8,
  actions: 3,
  data: 2048,
} as const;

/** A fact on a card: "Entry", "64,200". */
export interface EmbedField {
  name: string;
  value: string;
}

/** A button on a card: its label, and the link it opens or the id the app acts on (or both). */
export interface EmbedAction {
  label: string;
  link?: string | null;
  id?: string | null;
}

/** A card to send: `kind` and at least one of a title, a description, a field or a link. */
export interface EmbedInput {
  /** The app's word for what it is: `trade`. */
  kind: string;
  title?: string;
  description?: string;
  /** What the card opens: `https://` only. */
  link?: string | null;
  /** An accent colour, `#rrggbb`. */
  color?: string | null;
  fields?: EmbedField[];
  actions?: EmbedAction[];
  footer?: string;
  /** The app's own data: what its screens need to open the thing (`{ trade: '123' }`). */
  data?: Record<string, unknown> | null;
}

/** A card as read: every part there, empty where it has none. */
export interface Embed {
  kind: string;
  title: string;
  description: string;
  link: string | null;
  color: string | null;
  fields: EmbedField[];
  actions: { label: string; link: string | null; id: string | null }[];
  footer: string;
  data: Record<string, unknown> | null;
}

type Json = Record<string, unknown>;

const textOf = (j: unknown, key: string, most: number): string => {
  const v = j && typeof j === 'object' ? (j as Json)[key] : undefined;
  return typeof v === 'string' ? cut(v, most) : '';
};
const KIND = /^[a-z0-9][a-z0-9_.-]{0,31}$/;
const ACTION_ID = /^[A-Za-z0-9_.:-]{1,64}$/;
const COLOR = /^#[0-9a-fA-F]{6}$/;
// White space and control characters, as Rust's char::is_whitespace and is_control see them.
const BAD_IN_LINK = /[\p{White_Space}\p{Cc}]/u;

/**
 * `s` where it may be a card's link: `https://` and something after, short enough, no white space, control or format
 * characters, a host with no `@` in it (`https://bank.example@evil.example/` opens evil.example), and no `\`. The host
 * is there: a browser skips more slashes, so `https:///bank.example@evil.example/` opens evil.example too.
 */
export function embedLink(s: unknown): string | null {
  if (typeof s !== 'string') return null;
  const t = trim(s);
  const ok =
    t.length > 8 &&
    t.slice(0, 8).toLowerCase() === 'https://' &&
    [...t].length <= EMBED_LIMITS.link &&
    !BAD_IN_LINK.test(t) &&
    ![...t].some(isFormat) &&
    !t.includes('\\') &&
    /^[^/?#@]+(?:[/?#]|$)/.test(t.slice(8));
  return ok ? t : null;
}

const colorOf = (s: unknown): string | null => (typeof s === 'string' && COLOR.test(s) ? s.toLowerCase() : null);
// Measured as the core writes it, and handed on with plain numbers only: an app reads its own `64200.0` as 64200.
const dataOf = (v: unknown): Json | null =>
  isObject(v) && utf8(stringify(v)).length <= EMBED_LIMITS.data ? JSON.parse(JSON.stringify(v)) : null;

/** A card from what came, as much of it as a card may hold; null where it is not one. */
export function embedOf(j: unknown): Embed | null {
  if (!isObject(j)) return null;
  const fields: EmbedField[] = [];
  for (const f of Array.isArray(j.fl) ? j.fl : []) {
    if (fields.length >= EMBED_LIMITS.fields) break;
    const value = textOf(f, 'v', EMBED_LIMITS.fieldValue);
    if (value) fields.push({ name: textOf(f, 'n', EMBED_LIMITS.fieldName), value });
  }
  const actions: Embed['actions'] = [];
  for (const a of Array.isArray(j.ac) ? j.ac : []) {
    if (actions.length >= EMBED_LIMITS.actions) break;
    if (!isObject(a)) continue;
    const label = textOf(a, 'l', EMBED_LIMITS.label);
    const link = embedLink(a.u);
    const id = typeof a.id === 'string' && ACTION_ID.test(a.id) ? a.id : null;
    if (label && (link || id)) actions.push({ label, link, id });
  }
  const e: Embed = {
    kind: typeof j.k === 'string' && KIND.test(j.k) ? j.k : 'card',
    title: textOf(j, 'ti', EMBED_LIMITS.title),
    description: textOf(j, 'ds', EMBED_LIMITS.description),
    link: embedLink(j.u),
    color: colorOf(j.c),
    fields,
    actions,
    footer: textOf(j, 'ft', EMBED_LIMITS.footer),
    data: dataOf(j.d),
  };
  return e.title || e.description || e.fields.length || e.link ? e : null;
}

/** The cards in a message's `em`: the first {@link EMBEDS_MOST} that read as cards. */
export function embedsOf(em: unknown): Embed[] {
  const out: Embed[] = [];
  for (const j of Array.isArray(em) ? em : []) {
    if (out.length >= EMBEDS_MOST) break;
    const e = embedOf(j);
    if (e) out.push(e);
  }
  return out;
}

/** A card as said in a message. */
export function embedJson(e: EmbedInput | Embed): Json {
  const j: Json = { k: e.kind };
  if (e.title) j.ti = e.title;
  if (e.description) j.ds = e.description;
  if (e.link) j.u = e.link;
  if (e.color) j.c = e.color;
  if (e.fields?.length) j.fl = e.fields.map((f) => ({ n: f.name, v: f.value }));
  if (e.actions?.length)
    j.ac = e.actions.map((a) => {
      const o: Json = { l: a.label };
      if (a.link) o.u = a.link;
      if (a.id) o.id = a.id;
      return o;
    });
  if (e.footer) j.ft = e.footer;
  if (e.data) j.d = e.data;
  return j;
}

/**
 * Throws where `e` can't be sent as it is: what a reader would leave off is refused here instead, so a writer learns
 * of it. Long words are cut, as a message's are.
 */
export function checkEmbed(e: EmbedInput): void {
  const no = (why: string) => {
    throw new Error(why);
  };
  if (typeof e.kind !== 'string' || !KIND.test(e.kind))
    no(`an embed's kind is a short lowercase word ([a-z0-9_.-], 32 at most), not ${JSON.stringify(e.kind)}`);
  if (e.link != null && !embedLink(e.link)) no(`an embed's link is https:// only, 1024 characters at most: ${JSON.stringify(e.link)}`);
  if (e.color != null && !colorOf(e.color)) no(`an embed's colour is #rrggbb, not ${JSON.stringify(e.color)}`);
  const fields = e.fields ?? [];
  if (fields.length > EMBED_LIMITS.fields) no(`an embed has ${EMBED_LIMITS.fields} fields at most`);
  if (fields.some((f) => typeof f.value !== 'string' || !trim(f.value))) no("an embed's field needs a value");
  const actions = e.actions ?? [];
  if (actions.length > EMBED_LIMITS.actions) no(`an embed has ${EMBED_LIMITS.actions} actions at most`);
  for (const a of actions) {
    if (typeof a.label !== 'string' || !trim(a.label)) no("an embed's action needs a label");
    if (a.link == null && a.id == null) no("an embed's action needs a link or an id");
    if (a.link != null && !embedLink(a.link)) no("an embed action's link is https:// only, 1024 characters at most");
    if (a.id != null && !ACTION_ID.test(a.id)) no("an embed action's id is [A-Za-z0-9_.:-], 64 at most");
  }
  if (e.data != null && !dataOf(e.data)) no(`an embed's data is a JSON object of ${EMBED_LIMITS.data} bytes at most`);
  if (!trim(e.title ?? '') && !trim(e.description ?? '') && !fields.length && e.link == null)
    no('an embed needs a title, a description, a field or a link');
}

/** The card's line for a reader that doesn't know cards: its title (or kind), and its link. */
export function embedLine(e: Embed): string {
  const head = e.title || e.kind;
  return e.link ? `${head} · ${e.link}` : head;
}

/** A message's `x` where it has cards: a line for each, then its words. */
export function embedFallback(text: string, embeds: Embed[]): string {
  return [...embeds.map(embedLine), ...(text ? [text] : [])].join('\n');
}
