/**
 * The automod's two signed pieces (automod/README.md, "On the wire"), kept beside the roster as a space's description
 * is, never in it: an older build rebuilds a roster's signed bytes from the fields it knows, so a new field there would
 * have it refuse every roster.
 *
 * - {@link SpaceAutomod}: the space's rules, numbered, signed by its owner or an admin.
 * - {@link AutomodApproval}: a moderator letting one held message through, signed, so anyone catching a newcomer up
 *   can pass it on (the hub keeps only a room's newest packets).
 */
import { type Keys, fromHex, idOf, sha256, toHex, utf8, verify } from './crypto.ts';
import { isObject, stringify } from './json.ts';
import type { Roster } from './roster.ts';
import { TIME_MOST, intIn, timeOf } from './text.ts';
import { type AutomodRules, automodRulesJson, automodRulesOf } from './automod.ts';

type Json = Record<string, unknown>;
const hexKey = (s: unknown) => typeof s === 'string' && /^[0-9a-f]{66}$/.test(s);
const hexHash = (s: unknown) => typeof s === 'string' && /^[0-9a-f]{64}$/.test(s);
const hexSig = (s: unknown) => typeof s === 'string' && /^[0-9a-f]{128}$/.test(s);

function signedBy(keyHex: string, by: string, bytes: Uint8Array, sigHex: string): boolean {
  try {
    const k = fromHex(keyHex);
    return idOf(k) === by && verify(k, bytes, fromHex(sigHex));
  } catch {
    return false;
  }
}

/**
 * A space's automod rules as its owner or an admin set them. On the wire: `{t: automod, a: {r, v, by, k, s}}`, and with
 * an epoch `e` and the owner's signature of it `es`. Only the owner starts an epoch, and rules of a later one win
 * whatever the versions, so no admin's version can keep the owner from setting them.
 */
export class SpaceAutomod {
  readonly rules: AutomodRules;
  readonly version: number;
  readonly by: string;
  readonly byKey: string;
  readonly sig: string;
  /** 0: none yet, the rules an admin set before the owner ever did. */
  readonly epoch: number;
  /** The owner's signature over the epoch (128 hex), where the epoch is above 0. */
  readonly epochSig: string | null;

  constructor(rules: AutomodRules, version: number, by: string, byKey: string, sig: string, epoch = 0, epochSig: string | null = null) {
    this.rules = rules;
    this.version = version;
    this.by = by;
    this.byKey = byKey;
    this.sig = sig;
    this.epoch = epoch;
    this.epochSig = epochSig;
  }

  /**
   * `ghost-hangout automod|` and `{c, r, v, by, k}`, then `e` and `es` where there is an epoch: naming the room, so
   * rules can't be carried to another space.
   */
  static signedBytes(room: string, rules: AutomodRules, version: number, by: string, byKey: string, epoch = 0, epochSig: string | null = null): Uint8Array {
    const body: Json = { c: room, r: automodRulesJson(rules), v: version, by, k: byKey };
    if (epoch > 0) Object.assign(body, { e: epoch, es: epochSig });
    return utf8(`ghost-hangout automod|${stringify(body)}`);
  }

  /** The message an owner (their key, hex) signs to start epoch `epoch` of the rules of the space whose chat room is `room`. */
  static epochMessage(owner: string, room: string, epoch: number): Uint8Array {
    return utf8(`ghost-hangout automod epoch|${owner}|${room}|${epoch}`);
  }

  /** Signed as every reader reads them back ({@link automodRulesOf}): words trimmed, cut short, the most kept. */
  static sign(room: string, given: AutomodRules, version: number, keys: Keys, epoch = 0, epochSig: string | null = null): SpaceAutomod {
    const rules = automodRulesOf(automodRulesJson(given));
    const sig = keys.sign(SpaceAutomod.signedBytes(room, rules, version, keys.id, keys.publicHex, epoch, epochSig));
    return new SpaceAutomod(rules, version, keys.id, keys.publicHex, toHex(sig), epoch, epochSig);
  }

  /**
   * The rules to follow `before` (null: none): the owner starts a new epoch, numbered by the clock (`now`, in
   * milliseconds) so that it is later than any they began and no longer hold; an admin goes on in the one held.
   */
  static next(room: string, rules: AutomodRules, before: SpaceAutomod | null, owner: boolean, keys: Keys, now: number): SpaceAutomod {
    if (owner) {
      const epoch = Math.max(now, (before?.epoch ?? 0) + 1);
      return SpaceAutomod.sign(room, rules, 1, keys, epoch, toHex(keys.sign(SpaceAutomod.epochMessage(keys.publicHex, room, epoch))));
    }
    const version = before?.version ?? 0;
    if (version >= TIME_MOST) throw new Error("not allowed: the automod rules' version is at its ceiling; only the owner can set them");
    return SpaceAutomod.sign(room, rules, version + 1, keys, before?.epoch ?? 0, before?.epochSig ?? null);
  }

  toJson(): Json {
    const j: Json = { r: automodRulesJson(this.rules), v: this.version, by: this.by, k: this.byKey, s: this.sig };
    if (this.epoch > 0) Object.assign(j, { e: this.epoch, es: this.epochSig });
    return j;
  }

  /** From the wire; null where a field is missing or the version is below 1. Not yet checked: {@link trustedFor}. */
  static fromJson(j: unknown): SpaceAutomod | null {
    if (!j || typeof j !== 'object') return null;
    const o = j as Json;
    if (intIn(o.v, 1, TIME_MOST) === null || typeof o.by !== 'string' || !hexKey(o.k) || !hexSig(o.s)) return null;
    if (!isObject(o.r) && !Array.isArray(o.r)) return null;
    // An epoch is above 0 and signed, or not there at all.
    if ((o.e !== undefined || o.es !== undefined) && (intIn(o.e, 1, TIME_MOST) === null || !hexSig(o.es))) return null;
    return new SpaceAutomod(
      automodRulesOf(o.r), o.v as number, o.by, o.k as string, o.s as string, (o.e as number | undefined) ?? 0, (o.es as string | undefined) ?? null,
    );
  }

  /** Signed by the key it names, in the space whose chat room is `room`, its epoch by the owner of `roster`. */
  signedIn(room: string, roster: Roster): boolean {
    if (!signedBy(this.byKey, this.by, SpaceAutomod.signedBytes(room, this.rules, this.version, this.by, this.byKey, this.epoch, this.epochSig), this.sig)) return false;
    if (this.epoch === 0) return this.epochSig === null;
    try {
      return verify(fromHex(roster.owner), SpaceAutomod.epochMessage(roster.owner, room, this.epoch), fromHex(this.epochSig!));
    } catch {
      return false;
    }
  }

  /** Signed rightly ({@link signedIn}), by the space's owner or an admin ({@link Roster.canManage}). */
  trustedFor(room: string, roster: Roster): boolean {
    return this.signedIn(room, roster) && roster.canManage(this.by);
  }

  /** Whether these rules win over `than`: a later epoch, then a later version, then the signature that sorts last. */
  newerThan(than: SpaceAutomod | null): boolean {
    if (!than) return true;
    if (this.epoch !== than.epoch) return this.epoch > than.epoch;
    return this.version > than.version || (this.version === than.version && this.sig > than.sig);
  }
}

/** What an approval holds of a message's words ({@link automodText} in `chat.ts`): their SHA-256, in hex. */
export function automodWords(text: string): string {
  return toHex(sha256(utf8(text)));
}

/**
 * A moderator letting a held message through, as it stood at `edited` (0: never edited), with the words it had then:
 * other words under the same id and time are not let through. `{m, e, by, k, h, s}`.
 */
export class AutomodApproval {
  readonly id: string;
  readonly edited: number;
  readonly by: string;
  readonly byKey: string;
  /** The SHA-256 of what the automod read of it ({@link automodWords}), 64 hex. */
  readonly words: string;
  readonly sig: string;

  constructor(id: string, edited: number, by: string, byKey: string, words: string, sig: string) {
    this.id = id;
    this.edited = edited;
    this.by = by;
    this.byKey = byKey;
    this.words = words;
    this.sig = sig;
  }

  static signedBytes(room: string, id: string, edited: number, by: string, byKey: string, words: string): Uint8Array {
    return utf8(`ghost-hangout automod ok|${stringify({ c: room, m: id, e: edited, by, k: byKey, h: words })}`);
  }

  /** `text` is what the automod read of the message: `automodText` of it. */
  static sign(room: string, id: string, edited: number, text: string, keys: Keys): AutomodApproval {
    const words = automodWords(text);
    const sig = keys.sign(AutomodApproval.signedBytes(room, id, edited, keys.id, keys.publicHex, words));
    return new AutomodApproval(id, edited, keys.id, keys.publicHex, words, toHex(sig));
  }

  toJson(): Json {
    return { m: this.id, e: this.edited, by: this.by, k: this.byKey, h: this.words, s: this.sig };
  }

  static fromJson(j: unknown): AutomodApproval | null {
    if (!j || typeof j !== 'object') return null;
    const o = j as Json;
    if (typeof o.m !== 'string' || !o.m || [...o.m].length > 64 || timeOf(o.e) === null) return null;
    if (typeof o.by !== 'string' || !hexKey(o.k) || !hexHash(o.h) || !hexSig(o.s)) return null;
    return new AutomodApproval(o.m, o.e as number, o.by, o.k as string, o.h as string, o.s as string);
  }

  /** Signed by the key it names, in the space whose chat room is `room`. */
  signedIn(room: string): boolean {
    return signedBy(this.byKey, this.by, AutomodApproval.signedBytes(room, this.id, this.edited, this.by, this.byKey, this.words), this.sig);
  }

  /** Whether it is of a message that says `text` (what the automod reads of it) and was last edited at `edited`. */
  covers(edited: number, text: string): boolean {
    return this.edited >= edited && this.words === automodWords(text);
  }

  /** Whether its signer may let `writer`'s messages through: the owner, or one who manages messages above them. */
  countsFor(writer: string, roster: Roster): boolean {
    return roster.isOwner(this.by) || (roster.can(this.by, 'manageMessages') && roster.outranks(this.by, writer));
  }
}
