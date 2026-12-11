/**
 * Uplink's automod: whether a message is fine, held for review, or blocked, and whether a name is one to show, worked
 * out the same way on every device and in every Uplink library from the lexicon in `automod/lexicon.json`
 * (automod/README.md says how, step by step). It is no language model: it reads words, after undoing the usual ways
 * of hiding them (look-alike letters, accents, digits for letters, letters spaced out, letters repeated), and weighs
 * what it finds. Swearing on its own is let through; slurs and hate are blocked; threats, targeted abuse and scams are
 * held for a moderator, who may then let them through.
 */
import { LEXICON } from './automod_lexicon.ts';

/** How hard the automod looks: off, only the worst blocked, the default, or more held and blocked. */
export type AutomodLevel = 'off' | 'relaxed' | 'standard' | 'strict';

/** What becomes of a message: shown, held for a moderator, or not shown at all. */
export type AutomodAction = 'allow' | 'hold' | 'block';

/** Why. */
export type AutomodCategory = 'slur' | 'hate' | 'threat' | 'selfharm' | 'harassment' | 'sexual' | 'profanity' | 'spam' | 'custom';

/** What a local model reviewing held messages may do: nothing, say what it thinks, or let through and take away. */
export type AutomodAi = 'off' | 'suggest' | 'act';

/** A space's automod as its owner or an admin set it. */
export interface AutomodRules {
  level: AutomodLevel;
  /** Words or phrases of the space's own that are blocked, and that are held. */
  block: string[];
  hold: string[];
  /** Whether names are looked at too: one that isn't fit is shown as "Member" and a few letters of the id. */
  names: boolean;
  ai: AutomodAi;
  /** What becomes of each kind of message, where the owner chose otherwise than the level does; [AUTOMOD_KINDS] only. */
  kinds?: Partial<Record<AutomodCategory, AutomodAction>>;
}

/** The kinds an owner may set one by one; a space's own words are set by its own lists. */
export const AUTOMOD_KINDS: readonly AutomodCategory[] = ['slur', 'hate', 'threat', 'selfharm', 'harassment', 'sexual', 'profanity', 'spam'];

/** One thing found. `match` is the word found with its middle letters hidden, or the phrase as written. */
export interface AutomodReason {
  category: AutomodCategory;
  severity: number;
  match: string;
}

export interface AutomodVerdict {
  action: AutomodAction;
  /** 0 to 4: the worst found. */
  severity: number;
  /** The worst first. */
  reasons: AutomodReason[];
}

/** Whether a name is one to show, and if not, why. */
export interface AutomodNameVerdict {
  ok: boolean;
  category: AutomodCategory | null;
  match: string | null;
}

/** On unless an owner says otherwise: the standard level, names looked at, a local model only suggesting. */
export const AUTOMOD_DEFAULT: AutomodRules = Object.freeze({ level: 'standard', block: [], hold: [], names: true, ai: 'suggest' }) as AutomodRules;

/** A space's own lists hold this many words each, of up to this many characters. */
export const AUTOMOD_WORDS_MOST = 200;
export const AUTOMOD_WORD_LENGTH = 64;

const LEVELS: AutomodLevel[] = ['off', 'relaxed', 'standard', 'strict'];
const AIS: AutomodAi[] = ['off', 'suggest', 'act'];
const ACTIONS: AutomodAction[] = ['allow', 'hold', 'block'];

/** `rules` on the wire: `{l, b, h, n, ai}`, then `cat` (each kind set, in [AUTOMOD_KINDS]' order) where any is set. */
export function automodRulesJson(rules: AutomodRules): { l: string; b: string[]; h: string[]; n: boolean; ai: string; cat?: Record<string, string> } {
  const j: { l: string; b: string[]; h: string[]; n: boolean; ai: string; cat?: Record<string, string> } = { l: rules.level, b: [...rules.block], h: [...rules.hold], n: rules.names, ai: rules.ai };
  const cat: Record<string, string> = {};
  for (const k of AUTOMOD_KINDS) {
    const a = rules.kinds?.[k];
    if (a && ACTIONS.includes(a)) cat[k] = a;
  }
  if (Object.keys(cat).length > 0) j.cat = cat;
  return j;
}

/** Rules from the wire; what is missing or not understood is the default's. */
export function automodRulesOf(j: unknown): AutomodRules {
  const o = (j && typeof j === 'object' ? j : {}) as Record<string, unknown>;
  const words = (v: unknown) =>
    (Array.isArray(v) ? v : [])
      .filter((w): w is string => typeof w === 'string' && w.trim().length > 0)
      .map((w) => [...w.trim()].slice(0, AUTOMOD_WORD_LENGTH).join(''))
      .slice(0, AUTOMOD_WORDS_MOST);
  const cat = (o.cat && typeof o.cat === 'object' && !Array.isArray(o.cat) ? o.cat : {}) as Record<string, unknown>;
  const kinds: Partial<Record<AutomodCategory, AutomodAction>> = {};
  for (const k of AUTOMOD_KINDS) {
    if (Object.hasOwn(cat, k) && ACTIONS.includes(cat[k] as AutomodAction)) kinds[k] = cat[k] as AutomodAction;
  }
  return {
    level: LEVELS.includes(o.l as AutomodLevel) ? (o.l as AutomodLevel) : AUTOMOD_DEFAULT.level,
    block: words(o.b),
    hold: words(o.h),
    names: typeof o.n === 'boolean' ? o.n : AUTOMOD_DEFAULT.names,
    ai: AIS.includes(o.ai as AutomodAi) ? (o.ai as AutomodAi) : AUTOMOD_DEFAULT.ai,
    ...(Object.keys(kinds).length > 0 ? { kinds } : {}),
  };
}

// --- reading the words --------------------------------------------------------------------------------------------

type Ranges = readonly (readonly [number, number])[];
const within = (cp: number, ranges: Ranges) => ranges.some(([a, b]) => cp >= a && cp <= b);
const FOLD = LEXICON.fold as Record<string, string>;
const LEET = LEXICON.leet as Record<string, string>;
const HOMOGLYPHS = LEXICON.homoglyphs as Record<string, string>;
const ALLOW = new Set<string>(LEXICON.allow);
const YOU = new Set<string>(LEXICON.you);
const SETS = LEXICON.sets as Record<string, readonly string[]>;
const SUFFIXES: readonly string[] = LEXICON.suffixes;

function lower(cp: number): number {
  if (cp >= 0x41 && cp <= 0x5a) return cp + 0x20;
  if (cp >= 0x410 && cp <= 0x42f) return cp + 0x20;
  if (cp >= 0x400 && cp <= 0x40f) return cp + 0x50;
  if (cp >= 0x391 && cp <= 0x3a9 && cp !== 0x3a2) return cp + 0x20;
  return cp;
}

/** Each character as it is compared: marks and invisible ones gone, wide ones narrow, accents off, lower case. */
function mapped(text: string): string {
  let out = '';
  for (const ch of text) {
    let cp = ch.codePointAt(0)!;
    if (within(cp, LEXICON.drop)) continue;
    if (cp >= 0xff01 && cp <= 0xff5e) cp -= 0xfee0;
    const s = FOLD[String.fromCodePoint(cp)] ?? String.fromCodePoint(cp);
    for (const c of s) out += String.fromCodePoint(lower(c.codePointAt(0)!));
  }
  return out;
}

const SPACE = new Set([' ', '\t', '\n', '\r', '\f', '\v']);

/** Each web address as the one word `httplink`, and how many there were. */
function linksOut(s: string): { text: string; links: number } {
  let text = '';
  let links = 0;
  let i = 0;
  while (i < s.length) {
    if (s.startsWith('http://', i) || s.startsWith('https://', i) || s.startsWith('www.', i)) {
      let j = i;
      while (j < s.length && !SPACE.has(s[j]!)) j++;
      text += ' httplink ';
      links++;
      i = j;
    } else {
      text += s[i];
      i++;
    }
  }
  return { text, links };
}

const isLatin = (cp: number) => cp >= 0x61 && cp <= 0x7a;
const isLetter = (cp: number) => isLatin(cp) || cp >= 0xc0;

function tokenChar(cp: number): boolean {
  if (isLatin(cp) || (cp >= 0x30 && cp <= 0x39)) return true;
  if (cp < 0x80) return LEXICON.symbols.includes(String.fromCodePoint(cp));
  return cp >= 0xc0 && !within(cp, LEXICON.breaks);
}

/** A text as the automod reads it. */
interface Read {
  /** Its words, in order. */
  tokens: string[];
  /** Letters written apart ("n i c e"), each run of three or more as one word. */
  joined: string[];
  links: number;
  mentions: number;
}

function read(text: string): Read {
  const { text: s, links } = linksOut(mapped(text));
  const raw: string[] = [];
  let cur = '';
  for (const ch of s) {
    if (tokenChar(ch.codePointAt(0)!)) cur += ch;
    else if (cur) {
      raw.push(cur);
      cur = '';
    }
  }
  if (cur) raw.push(cur);
  let mentions = 0;
  const tokens: string[] = [];
  for (let t of raw) {
    if (t.startsWith('@')) {
      while (t.startsWith('@')) t = t.slice(1);
      if (!t) continue;
      mentions++;
    }
    if ([...t].some((c) => isLatin(c.codePointAt(0)!))) {
      let m = '';
      for (const c of t) m += HOMOGLYPHS[c] ?? LEET[c] ?? c;
      tokens.push(m);
    } else {
      let m = '';
      for (const c of t) if (!LEXICON.symbols.includes(c)) m += c;
      if (m) tokens.push(m);
    }
  }
  const joined: string[] = [];
  let run: string[] = [];
  const close = () => {
    if (run.length >= 3) joined.push(run.join(''));
    run = [];
  };
  for (const t of tokens) {
    const cps = [...t];
    if (cps.length === 1 && isLetter(cps[0]!.codePointAt(0)!)) run.push(t);
    else close();
  }
  close();
  return { tokens, joined, links, mentions };
}

// --- matching ------------------------------------------------------------------------------------------------------

type Run = [string, number];

function runs(s: string): Run[] {
  const out: Run[] = [];
  for (const c of s) {
    const last = out[out.length - 1];
    if (last && last[0] === c) last[1]++;
    else out.push([c, 1]);
  }
  return out;
}

const fits = (tr: Run[], at: number, mr: Run[]) => mr.every(([c, n], k) => tr[at + k]![0] === c && tr[at + k]![1] >= n);

/** `token` is `term`, its letters repeated or not, with nothing after it but one of `suffixes`. */
function isWord(token: string, term: string, suffixes: readonly string[]): boolean {
  if (ALLOW.has(token)) return false;
  const tr = runs(token);
  const mr = runs(term);
  if (tr.length < mr.length || !fits(tr, 0, mr)) return false;
  const rest = tr
    .slice(mr.length)
    .map(([c, n]) => c.repeat(n))
    .join('');
  return rest === '' || suffixes.includes(rest);
}

/** `term` is somewhere in `token`, its letters repeated or not. */
function holds(token: string, term: string): boolean {
  if (ALLOW.has(token)) return false;
  const tr = runs(token);
  const mr = runs(term);
  for (let i = 0; i + mr.length <= tr.length; i++) if (fits(tr, i, mr)) return true;
  return false;
}

/** `token` is `term` with some of its letters starred out ("n*gger"), two letters at least showing. */
function starred(token: string, term: string): boolean {
  if (!token.includes('*')) return false;
  const a = [...token];
  const b = [...term];
  if (a.length !== b.length || a.filter((c) => c !== '*').length < 2) return false;
  return a.every((c, i) => c === '*' || c === b[i]);
}

function wordIs(token: string, p: string): boolean {
  if (p === '*') return true;
  if (p.startsWith('{') && p.endsWith('}')) return (SETS[p.slice(1, -1)] ?? []).some((w) => isWord(token, w, SUFFIXES));
  return p.split('|').some((alt) => isWord(token, alt, SUFFIXES));
}

/** Where the words of `pattern` follow one another in `tokens`: the words found, or null. */
function phraseAt(tokens: string[], pattern: string[]): string | null {
  for (let i = 0; i + pattern.length <= tokens.length; i++) {
    if (pattern.every((p, k) => wordIs(tokens[i + k]!, p))) return tokens.slice(i, i + pattern.length).join(' ');
  }
  return null;
}

/** The middle letters of a word hidden: "n****r". */
function hidden(word: string): string {
  const c = [...word];
  return c.length <= 2 ? word : c[0] + '*'.repeat(c.length - 2) + c[c.length - 1];
}

interface Term {
  t: string;
  c: string;
  s: number;
  x?: boolean;
  n?: string;
  sx?: readonly string[];
}

const TERMS = LEXICON.terms as readonly Term[];
const suffixesOf = (t: Term) => (t.sx ? [...SUFFIXES, ...t.sx] : SUFFIXES);

/** A word or phrase of `r`'s, as it was found there, or null. */
function found(r: Read, t: Term): string | null {
  if (t.t.includes(' ')) return phraseAt(r.tokens, t.t.split(' '));
  const sx = suffixesOf(t);
  for (const tok of [...r.tokens, ...r.joined]) {
    if (isWord(tok, t.t, sx) || (t.x && holds(tok, t.t)) || (t.s >= 3 && starred(tok, t.t))) return hidden(t.t);
  }
  return null;
}

/** One of a space's own words or phrases, read as a message's are. */
function ownFound(r: Read, word: string): string | null {
  const w = read(word).tokens;
  if (w.length === 0) return null;
  if (w.length === 1) return [...r.tokens, ...r.joined].some((tok) => isWord(tok, w[0]!, SUFFIXES)) ? hidden(w[0]!) : null;
  for (let i = 0; i + w.length <= r.tokens.length; i++) {
    if (w.every((p, k) => isWord(r.tokens[i + k]!, p, []))) return w.join(' ');
  }
  return null;
}

/** What becomes of `text` under `rules` (the default's where none are given). */
export function automodCheck(text: string, rules: AutomodRules = AUTOMOD_DEFAULT): AutomodVerdict {
  if (rules.level === 'off') return { action: 'allow', severity: 0, reasons: [] };
  const r = read(text);
  const reasons: AutomodReason[] = [];
  const add = (category: string, severity: number, match: string) => {
    if (severity > 0) reasons.push({ category: category as AutomodCategory, severity, match });
  };
  for (const t of TERMS) {
    if (t.s <= 0) continue;
    const m = found(r, t);
    if (m !== null) add(t.c, t.s, m);
  }
  for (const combo of LEXICON.combos as readonly { all: readonly (readonly string[])[]; none?: readonly (readonly string[])[]; c: string; s: number }[]) {
    const any = (group: readonly string[]) => r.tokens.some((tok) => group.some((w) => isWord(tok, w, SUFFIXES)));
    if (combo.all.every(any) && !(combo.none ?? []).some(any)) add(combo.c, combo.s, 'scam');
  }
  const limits = LEXICON.limits;
  if (r.links >= limits.links) add('spam', 2, 'links');
  if (r.mentions >= limits.mentions) add('spam', 3, 'mentions');
  const seen = new Map<string, number>();
  for (const tok of r.tokens) if ([...tok].length >= 2) seen.set(tok, (seen.get(tok) ?? 0) + 1);
  if ([...seen.values()].some((n) => n >= limits.repeat)) add('spam', 2, 'repeat');
  for (const [words, severity] of [[rules.hold, 3], [rules.block, 4]] as const) {
    for (const w of words) {
      const m = ownFound(r, w);
      if (m !== null) add('custom', severity, m);
    }
  }
  // Abuse aimed at someone ("you", "ur", an @mention) weighs one more, up to held.
  if (r.mentions > 0 || r.tokens.some((t) => YOU.has(t))) {
    for (const x of reasons) if (x.category === 'harassment') x.severity = Math.max(x.severity, Math.min(x.severity + 1, 3));
  }
  reasons.sort((a, b) => b.severity - a.severity);
  const severity = reasons[0]?.severity ?? 0;
  // Each thing found is weighed by its kind's own setting where the owner chose one, else by the level; the
  // message goes the hardest way any of them does.
  const lv = LEXICON.levels[rules.level];
  let action: AutomodAction = 'allow';
  for (const x of reasons) {
    const a = rules.kinds?.[x.category] ?? (x.severity >= lv.block ? 'block' : x.severity >= lv.hold ? 'hold' : 'allow');
    if (ACTIONS.indexOf(a) > ACTIONS.indexOf(action)) action = a;
  }
  return { action, severity, reasons };
}

/** Whether `name` is one to show under `rules` (the default's where none are given). */
export function automodCheckName(name: string, rules: AutomodRules = AUTOMOD_DEFAULT): AutomodNameVerdict {
  const fine: AutomodNameVerdict = { ok: true, category: null, match: null };
  if (rules.level === 'off' || !rules.names) return fine;
  const r = read(name);
  const whole = r.tokens.join('');
  if (!whole) return fine;
  const hit = (t: string, how: string | undefined, sx: readonly string[]): boolean => {
    const flat = t.split(' ').join('');
    if (how === 'sub' && [...flat].length >= 4) return holds(whole, flat) || r.tokens.some((tok) => holds(tok, flat));
    return r.tokens.some((tok) => isWord(tok, flat, sx)) || isWord(whole, flat, sx);
  };
  for (const t of TERMS) {
    if (!t.n || t.t.includes('{') || rules.kinds?.[t.c as AutomodCategory] === 'allow') continue;
    if (hit(t.t, t.n, suffixesOf(t))) return { ok: false, category: t.c as AutomodCategory, match: hidden(t.t.split(' ').join('')) };
  }
  for (const w of rules.block) {
    const flat = read(w).tokens.join('');
    if (flat && hit(flat, 'sub', SUFFIXES)) return { ok: false, category: 'custom', match: hidden(flat) };
  }
  return fine;
}

/** What a name not fit to show is shown as: "Member" and the first four letters of the id. */
export function automodStandIn(id: string): string {
  return `Member ${id.slice(0, 4)}`;
}
