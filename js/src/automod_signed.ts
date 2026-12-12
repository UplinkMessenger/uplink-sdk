/**
 * The automod's two signed pieces (automod/README.md, "On the wire"), kept beside the roster as a space's description
 * is, never in it: an older build rebuilds a roster's signed bytes from the fields it knows, so a new field there would
 * have it refuse every roster.
 *
 * - {@link SpaceAutomod}: the space's rules, numbered, signed by its owner or an admin.
 * - {@link AutomodApproval}: a moderator letting one held message through, signed, so anyone catching a newcomer up
 *   can pass it on (the hub keeps only a room's newest packets).
 */
import { type Keys, fromHex, idOf, toHex, utf8, verify } from './crypto.ts';
import { stringify } from './json.ts';
import type { Roster } from './roster.ts';
import { TIME_MOST, intIn, timeOf } from './text.ts';
import { type AutomodRules, automodRulesJson, automodRulesOf } from './automod.ts';

type Json = Record<string, unknown>;
const hexKey = (s: unknown) => typeof s === 'string' && /^[0-9a-f]{66}$/.test(s);
const hexSig = (s: unknown) => typeof s === 'string' && /^[0-9a-f]{128}$/.test(s);

function signedBy(keyHex: string, by: string, bytes: Uint8Array, sigHex: string): boolean {
  try {
    const k = fromHex(keyHex);
    return idOf(k) === by && verify(k, bytes, fromHex(sigHex));
  } catch {
    return false;
  }
}

/** A space's automod rules as its owner or an admin set them. On the wire: `{t: automod, a: {r, v, by, k, s}}`. */
export class SpaceAutomod {
  readonly rules: AutomodRules;
  readonly version: number;
  readonly by: string;
  readonly byKey: string;
  readonly sig: string;

  constructor(rules: AutomodRules, version: number, by: string, byKey: string, sig: string) {
    this.rules = rules;
    this.version = version;
    this.by = by;
    this.byKey = byKey;
    this.sig = sig;
  }

  /** `ghost-hangout automod|` and `{c, r, v, by, k}`: naming the room, so rules can't be carried to another space. */
  static signedBytes(room: string, rules: AutomodRules, version: number, by: string, byKey: string): Uint8Array {
    return utf8(`ghost-hangout automod|${stringify({ c: room, r: automodRulesJson(rules), v: version, by, k: byKey })}`);
  }

  /** Signed as every reader reads them back ({@link automodRulesOf}): words trimmed, cut short, the most kept. */
  static sign(room: string, given: AutomodRules, version: number, keys: Keys): SpaceAutomod {
    const rules = automodRulesOf(automodRulesJson(given));
    const sig = keys.sign(SpaceAutomod.signedBytes(room, rules, version, keys.id, keys.publicHex));
    return new SpaceAutomod(rules, version, keys.id, keys.publicHex, toHex(sig));
  }

  toJson(): Json {
    return { r: automodRulesJson(this.rules), v: this.version, by: this.by, k: this.byKey, s: this.sig };
  }

  /** From the wire; null where a field is missing or the version is below 1. Not yet checked: {@link trustedFor}. */
  static fromJson(j: unknown): SpaceAutomod | null {
    if (!j || typeof j !== 'object') return null;
    const o = j as Json;
    if (intIn(o.v, 1, TIME_MOST) === null || typeof o.by !== 'string' || !hexKey(o.k) || !hexSig(o.s)) return null;
    if (!o.r || typeof o.r !== 'object') return null;
    return new SpaceAutomod(automodRulesOf(o.r), o.v as number, o.by, o.k as string, o.s as string);
  }

  /** Signed by the key it names, that key the space owner's or an admin's ({@link Roster.canManage}). */
  trustedFor(room: string, roster: Roster): boolean {
    return signedBy(this.byKey, this.by, SpaceAutomod.signedBytes(room, this.rules, this.version, this.by, this.byKey), this.sig) && roster.canManage(this.by);
  }
}

/** A moderator letting a held message through, as it stood at `edited` (0: never edited). `{m, e, by, k, s}`. */
export class AutomodApproval {
  readonly id: string;
  readonly edited: number;
  readonly by: string;
  readonly byKey: string;
  readonly sig: string;

  constructor(id: string, edited: number, by: string, byKey: string, sig: string) {
    this.id = id;
    this.edited = edited;
    this.by = by;
    this.byKey = byKey;
    this.sig = sig;
  }

  static signedBytes(room: string, id: string, edited: number, by: string, byKey: string): Uint8Array {
    return utf8(`ghost-hangout automod ok|${stringify({ c: room, m: id, e: edited, by, k: byKey })}`);
  }

  static sign(room: string, id: string, edited: number, keys: Keys): AutomodApproval {
    const sig = keys.sign(AutomodApproval.signedBytes(room, id, edited, keys.id, keys.publicHex));
    return new AutomodApproval(id, edited, keys.id, keys.publicHex, toHex(sig));
  }

  toJson(): Json {
    return { m: this.id, e: this.edited, by: this.by, k: this.byKey, s: this.sig };
  }

  static fromJson(j: unknown): AutomodApproval | null {
    if (!j || typeof j !== 'object') return null;
    const o = j as Json;
    if (typeof o.m !== 'string' || !o.m || [...o.m].length > 64 || timeOf(o.e) === null) return null;
    if (typeof o.by !== 'string' || !hexKey(o.k) || !hexSig(o.s)) return null;
    return new AutomodApproval(o.m, o.e as number, o.by, o.k as string, o.s as string);
  }

  /** Signed by the key it names, in the space whose chat room is `room`. */
  signedIn(room: string): boolean {
    return signedBy(this.byKey, this.by, AutomodApproval.signedBytes(room, this.id, this.edited, this.by, this.byKey), this.sig);
  }

  /** Whether its signer may let `writer`'s messages through: the owner, or one who manages messages above them. */
  countsFor(writer: string, roster: Roster): boolean {
    return roster.isOwner(this.by) || (roster.can(this.by, 'manageMessages') && roster.outranks(this.by, writer));
  }
}
