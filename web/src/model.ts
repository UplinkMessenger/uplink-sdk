/**
 * What the drop-in chat shows, worked out apart from the page: which hub, what this tab is called there, names, links in
 * text, runs of messages by one writer, days, and who is typing. No DOM here, so it is tested in Node.
 */
import type { Message } from '../../js/src/chat.ts';

/** Uplink's own relay: where a space whose link names none lives. */
export const DEFAULT_HUB = 'wss://satellite.im/hub';

/** The hub a space lives on: the page's choice, else the relay its link names, else Uplink's own. */
export function hubFor(relay: string | null, chosen?: string | null): string {
  const c = chosen?.trim();
  if (c) return c;
  if (relay) return `wss://${relay}/hub`;
  return DEFAULT_HUB;
}

/**
 * The device a tab signs in as: the site, and a mark of the tab's own. A hub lets one name sign in from 8 devices and
 * a newer connection from the same device takes the older one's place, so two tabs of one site must not share one.
 */
export function deviceLabel(host: string, mark: string): string {
  const room = 64 - 'web  '.length - mark.length;
  return `web ${(host || 'page').slice(0, Math.max(0, room))} ${mark}`;
}

/** The longest name the chat takes. */
export const NAME_MOST = 40;

/** A name as written: trimmed, runs of space made one, {@link NAME_MOST} characters at most. */
export function cleanName(s: string): string {
  return [...s.replace(/\s+/g, ' ').trim()].slice(0, NAME_MOST).join('').trim();
}

/** The name to show for someone: theirs, or Guest and the start of their id. */
export function shownName(name: string, id: string): string {
  return name.trim() || `Guest ${id.slice(0, 4)}`;
}

/** A run of text, or a link. */
export interface Piece {
  text: string;
  href?: string;
}

/**
 * `text` cut into plain runs and links: http and https only, with the sentence's punctuation after a link left out
 * of it (a closing bracket stays where the link opened one).
 */
export function linkify(text: string): Piece[] {
  const out: Piece[] = [];
  let last = 0;
  for (const m of text.matchAll(/\bhttps?:\/\/[^\s<>"']+/gi)) {
    let url = m[0];
    for (;;) {
      const ch = url.at(-1)!;
      if (!/[.,;:!?)\]}*_~]/.test(ch)) break;
      if (ch === ')' && count(url, '(') >= count(url, ')')) break;
      url = url.slice(0, -1);
    }
    if (!/^https?:\/\/[^/?#]+/i.test(url)) continue;
    const at = m.index!;
    if (at > last) out.push({ text: text.slice(last, at) });
    out.push({ text: url, href: url });
    last = at + url.length;
  }
  if (last < text.length) out.push({ text: text.slice(last) });
  return out;
}

function count(s: string, ch: string): number {
  let n = 0;
  for (const c of s) if (c === ch) n++;
  return n;
}

/** `text` on one line, `most` characters at most, with an ellipsis where it was cut. */
export function snippet(text: string, most = 80): string {
  const one = text.replace(/\s+/g, ' ').trim();
  const chars = [...one];
  return chars.length > most ? `${chars.slice(0, most - 1).join('').trimEnd()}…` : one;
}

/** A message as the list shows it. */
export interface Row {
  message: Message;
  /** It starts a run by one writer: their name and the time go above it. */
  head: boolean;
  /** The day it begins, where it is the first of its day. */
  day: string | null;
}

/** How long one writer's run lasts between messages. */
export const RUN_MS = 5 * 60_000;

/**
 * The messages as rows: runs by one writer within {@link RUN_MS}, and a day's name over its first. `apart`: each its own
 * (a feed's posts), every one with its writer's name. A run is all signed or all not, so that what is said of the one
 * under the name is true of those after it.
 */
export function rows(messages: readonly Message[], now = Date.now(), apart = false): Row[] {
  const out: Row[] = [];
  let prev: Message | null = null;
  for (const m of messages) {
    const newDay = !prev || dayKey(prev.at) !== dayKey(m.at);
    const head =
      apart ||
      newDay ||
      !prev ||
      prev.from !== m.from ||
      prev.name !== m.name ||
      prev.signed !== m.signed ||
      m.at - prev.at > RUN_MS ||
      m.replyTo != null;
    out.push({ message: m, head, day: newDay ? dayLabel(m.at, now) : null });
    prev = m;
  }
  return out;
}

function dayKey(at: number): string {
  const d = new Date(at);
  return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`;
}

/** Today, Yesterday, or the date. */
export function dayLabel(at: number, now = Date.now()): string {
  if (dayKey(at) === dayKey(now)) return 'Today';
  if (dayKey(at) === dayKey(now - 86_400_000)) return 'Yesterday';
  const d = new Date(at);
  const sameYear = d.getFullYear() === new Date(now).getFullYear();
  return d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric', year: sameYear ? undefined : 'numeric' });
}

/** The time of day, as the reader's clock says it. */
export function timeLabel(at: number): string {
  return new Date(at).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
}

/** How long someone counts as typing after they last said so. */
export const TYPING_MS = 6000;

/** Who is typing: each says so now and then while they type, and stops; one who goes quiet stops by themselves. */
export class Typing {
  readonly #until = new Map<string, number>();

  set(id: string, on: boolean, now = Date.now()): void {
    if (on) this.#until.set(id, now + TYPING_MS);
    else this.#until.delete(id);
  }

  /** Those typing now, in the order they started. */
  who(now = Date.now()): string[] {
    for (const [id, until] of this.#until) if (until <= now) this.#until.delete(id);
    return [...this.#until.keys()];
  }
}

/** The line under the messages while people type. */
export function typingLine(names: readonly string[]): string {
  if (names.length === 0) return '';
  if (names.length === 1) return `${names[0]} is typing…`;
  if (names.length === 2) return `${names[0]} and ${names[1]} are typing…`;
  return `${names.length} people are typing…`;
}

/**
 * The messages the chat shows, by id: kept here rather than read from the library's chat, so a reconnect (a new chat)
 * keeps what was on screen while what was missed comes in.
 */
export class Store {
  readonly #byId = new Map<string, Message>();
  #sorted: Message[] | null = [];
  readonly most: number;

  constructor(most = 1000) {
    this.most = most;
  }

  /** Takes a message; false where it was held already. */
  add(m: Message): boolean {
    if (this.#byId.has(m.id)) return false;
    this.#byId.set(m.id, { ...m });
    this.#sorted = null;
    if (this.#byId.size > this.most) {
      const oldest = this.list()[0]!;
      this.#byId.delete(oldest.id);
      this.#sorted = null;
    }
    return true;
  }

  /** Changes the words of the message `id` where `from` wrote the one shown: the id alone says nothing of whose it is. */
  edit(id: string, from: string, text: string, at = Date.now()): boolean {
    const m = this.#byId.get(id);
    if (m?.from !== from) return false;
    m.text = text;
    m.edited = at;
    return true;
  }

  /** One's own, held by the automod as it went, let through: no longer marked. */
  released(id: string): boolean {
    const m = this.#byId.get(id);
    if (!m?.automod) return false;
    delete m.automod;
    return true;
  }

  /** Takes away the message `id` where `from` wrote the one shown, as {@link Store.edit}. */
  drop(id: string, from: string): boolean {
    if (this.#byId.get(id)?.from !== from) return false;
    this.#byId.delete(id);
    this.#sorted = null;
    return true;
  }

  clear(): void {
    this.#byId.clear();
    this.#sorted = null;
  }

  get(id: string): Message | undefined {
    return this.#byId.get(id);
  }

  get size(): number {
    return this.#byId.size;
  }

  /** Oldest first, by when written and then id. */
  list(): Message[] {
    this.#sorted ??= [...this.#byId.values()].sort((a, b) => a.at - b.at || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
    return this.#sorted;
  }
}

/** How long to wait before the `tries`th reconnect: 1 s, doubling, 30 s at most, a little spread so tabs don't crowd. */
export function backoff(tries: number, jitter = Math.random()): number {
  const base = Math.min(30_000, 1000 * 2 ** Math.max(0, tries));
  return Math.round(base * (0.8 + 0.4 * jitter));
}

/**
 * What a page writes to embed a space's chat. With `integrity` the visitor's browser runs the script only where it is
 * byte for byte the one named, so `script` is then a file that never changes.
 */
export function embedSnippet(o: { script: string; integrity?: string; link: string; mode?: string; theme?: string; height?: string }): string {
  const attrs = [`space="${attr(o.link)}"`];
  if (o.mode && o.mode !== 'chat') attrs.push(`mode="${attr(o.mode)}"`);
  if (o.theme && o.theme !== 'auto') attrs.push(`theme="${attr(o.theme)}"`);
  const style = o.height ? ` style="height: ${attr(o.height)}"` : '';
  const pinned = o.integrity ? ` integrity="${attr(o.integrity)}" crossorigin="anonymous"` : '';
  return `<script src="${attr(o.script)}"${pinned} defer></script>\n<uplink-chat ${attrs.join(' ')}${style}></uplink-chat>`;
}

function attr(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
}

/** A message in a line: its words, or its first card's title where it has none. */
const AUTOMOD_CATEGORY: Record<string, string> = {
  slur: 'a slur',
  hate: 'hate',
  threat: 'a threat',
  selfharm: 'urging self-harm',
  harassment: 'abuse',
  sexual: 'something sexual',
  profanity: 'swearing',
  spam: 'spam or a scam',
  custom: 'a word this space blocks',
};

/** What a visitor is told where the automod wouldn't send their words; null where `error` is something else. */
export function automodRefusal(error: string): string | null {
  const m = /^blocked by the automod: ([a-z]+)$/.exec(error);
  if (!m) return null;
  return `Not sent: this space's automod blocks ${AUTOMOD_CATEGORY[m[1]!] ?? 'it'}. Change it and send again.`;
}

export function summary(m: Message): string {
  return m.text || m.embeds?.[0]?.title || m.embeds?.[0]?.kind || '';
}

/** The host a card's link opens, shown on the card so a reader sees where it goes; '' where none. */
export function hostOf(link: string | null): string {
  if (!link) return '';
  try {
    return new URL(link).host;
  } catch {
    return '';
  }
}

/** A thread as the list shows it under its message: how many have written in it, and the latest. */
export interface ThreadInfo {
  count: number;
  last: Message;
}

/** The threads in `messages` (oldest first), by the id of the message each hangs from. */
export function threadsOf(messages: readonly Message[]): Map<string, ThreadInfo> {
  const out = new Map<string, ThreadInfo>();
  for (const m of messages) {
    if (!m.thread) continue;
    out.set(m.thread, { count: (out.get(m.thread)?.count ?? 0) + 1, last: m });
  }
  return out;
}

/**
 * Whether `m` is drawn in the main list: it isn't in a thread, or it is in one whose message isn't held (from before
 * the history reaches), so it isn't lost. In a feed only posts are drawn: a comment whose post isn't held stays out of
 * the list, or anyone who may only comment could post by naming a post that isn't there.
 */
export function inMain(m: Message, held: (id: string) => boolean, feed = false): boolean {
  return !m.thread || (!feed && !held(m.thread));
}

/** What the button under a message says: a feed's post's comments, or a chat message's thread's replies. */
export function threadLabel(count: number, feed: boolean): string {
  if (feed) return count === 0 ? 'Comment' : `${count} comment${count === 1 ? '' : 's'}`;
  return `${count} repl${count === 1 ? 'y' : 'ies'}`;
}

/** The pill over the list while new ones come in out of sight: messages, a feed's posts or a thread's comments. */
export function newLabel(n: number, what: 'message' | 'post' | 'comment'): string {
  return `${n} new ${what}${n === 1 ? '' : 's'}`;
}
