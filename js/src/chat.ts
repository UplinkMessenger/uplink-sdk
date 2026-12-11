/**
 * A space's chat (`lib/voice/hangout.dart`, `HangoutRoom`; `core/src/chat.rs`): its room on the hub, sealed with the
 * space's key, where messages, edits, deletions, the roster and moderation are said. Each packet is JSON with its kind
 * in `t`.
 *
 * History: the hub keeps the newest kept packets of a room (a message, an edit, a deletion, the roster) for whoever
 * joins later; coming in, a device also asks (`sync?`) for what it missed, and the one there with the lowest name
 * answers (`hist`), so one copy comes back, not one from each.
 */
import { open as openSealed, randomBytes, seal, toHex, utf8 } from './crypto.ts';
import { type Embed, type EmbedInput, EMBEDS_MOST, checkEmbed, embedFallback, embedJson, embedOf, embedsOf } from './embed.ts';
import { Emitter } from './emitter.ts';
import type { Hub, HubEvent } from './hub.ts';
import { stringify } from './json.ts';
import { type Perm, permToWrite, Role, Roster } from './roster.ts';
import type { Space } from './space.ts';
import {
  type AutomodRules, type AutomodVerdict, AUTOMOD_DEFAULT, automodCheck, automodCheckName, automodStandIn,
} from './automod.ts';
import { AutomodApproval, SpaceAutomod } from './automod_signed.ts';

/** The most messages kept here and handed to someone catching up. */
export const KEEP = 5000;
const ANSWER_MOST = 1000;
/** Whether rules `a` win over `b`: a later version, or at the same one, the signature that sorts last. */
function newer(a: SpaceAutomod, b: SpaceAutomod): boolean {
  return a.version > b.version || (a.version === b.version && a.sig > b.sig);
}

/** The most moderators' approvals kept of one message, and handed on in one packet (each about 290 bytes as said). */
const SIGNERS_MOST = 8;
const APPROVALS_AT_ONCE = 100;
/** The most bytes in a message as said, to go in one of the hub's packets (64 KB, sealed) and one lot of a history. */
export const MESSAGE_MOST = 48_000;

type Json = Record<string, unknown>;

const isCount = (v: unknown): v is number => typeof v === 'number' && Number.isInteger(v) && v >= 0;

/** A message in a space's chat. */
export interface Message {
  /** 16 hex digits, made by its writer. */
  id: string;
  /** Its writer's name on the hub, as the hub said it. */
  from: string;
  /** The name its writer wrote under. */
  name: string;
  /** The words. */
  text: string;
  /** When it was written, in milliseconds since 1970. */
  at: number;
  /** When it was last edited. */
  edited: number | null;
  /** The message it replies to. */
  replyTo: string | null;
  /** The thread it is in: the id of the message the thread hangs from. */
  thread: string | null;
  /** Its cards ({@link Embed}): what an app built on Uplink put in it. */
  embeds: Embed[];
  /** Everything it said, for what this library doesn't read yet (files, stickers, polls…). */
  raw: Json;
  /**
   * Where the automod held or blocked it ({@link SpaceChat.held}): why. On this install's own message, held: the others
   * see it only once a moderator lets it through.
   */
  automod?: AutomodVerdict;
}

/** What the automod reads of a message: its words, and its cards' titles and lines. */
export function automodText(m: Message): string {
  return [m.text, ...m.embeds.flatMap((e) => [e.title, e.description, e.footer, ...e.fields.map((f) => `${f.name} ${f.value}`)])].join('\n');
}

/** A message as said in the room: who wrote it is not in it, since the hub says who sent it. */
export function messageJson(m: Message): Json {
  const j: Json = { id: m.id, x: m.text, at: m.at, n: m.name };
  if (m.embeds?.length) {
    j.x = embedFallback(m.text, m.embeds);
    j.w = m.text;
    j.em = m.embeds.map(embedJson);
  }
  if (m.edited != null) j.ed = m.edited;
  if (m.replyTo != null) j.rp = { id: m.replyTo };
  if (m.thread != null) j.th = m.thread;
  return j;
}

/** A message from what `from` said; null where it is not one. */
export function messageOf(j: Json, from: string): Message | null {
  const { id, x, at } = j;
  if (typeof id !== 'string' || typeof x !== 'string' || !isCount(at)) return null;
  const embeds = embedsOf(j.em);
  const extras = 'a' in j || 'st' in j || 'pl' in j || embeds.length > 0;
  const text = (extras ? (typeof j.w === 'string' ? j.w : '') : x).trim();
  if (!text && !extras) return null;
  const th = typeof j.th === 'string' && j.th && j.th.length <= 64 && j.th !== id ? j.th : null;
  const rp = j.rp && typeof j.rp === 'object' && typeof (j.rp as Json).id === 'string' ? ((j.rp as Json).id as string) : null;
  return {
    id,
    from,
    name: typeof j.n === 'string' ? j.n.trim() : '',
    text: [...text].slice(0, 4000).join(''),
    at,
    edited: isCount(j.ed) ? j.ed : null,
    replyTo: rp,
    thread: th,
    embeds,
    raw: j,
  };
}

function stored(m: Message): Json {
  return { ...(m.raw && typeof m.raw === 'object' ? m.raw : messageJson(m)), f: m.from };
}

/** Someone in the space's chat. */
export interface Person {
  id: string;
  name: string;
  username: string | null;
}

/** What happens in a space's chat. */
export type ChatEvent =
  /** A message, new or caught up on. */
  | { type: 'message'; message: Message }
  /** A message was edited. */
  | { type: 'edited'; id: string; text: string }
  /** A message was taken away. */
  | { type: 'deleted'; id: string }
  /** Someone said who they are. */
  | { type: 'hello'; person: Person }
  /** Someone left. */
  | { type: 'left'; id: string }
  /** Someone started or stopped typing. */
  | { type: 'typing'; id: string; on: boolean }
  /** A newer roster was taken. */
  | { type: 'roster'; roster: Roster }
  /** The automod held or blocked a message ({@link SpaceChat.held}); a moderator may let it through. */
  | { type: 'held'; message: Message; verdict: AutomodVerdict }
  /** A moderator let a held message through: a `message` event follows. */
  | { type: 'released'; id: string; by: string }
  /** The space's automod rules changed. */
  | { type: 'automod'; rules: AutomodRules }
  /** This install was put out of the space. */
  | { type: 'removed'; banned: boolean }
  /** The relay connection closed (`code` as the hub's {@link HubEvent} said it). */
  | { type: 'closed'; code: number | null };

const order = (a: Message, b: Message) => a.at - b.at || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);

/** A space's chat, open: joined on the hub, hearing and saying. */
export class SpaceChat {
  readonly hub: Hub;
  readonly space: Space;
  readonly room: string;
  #name: string;
  #roster: Roster;
  /** Oldest first, by when written and then id. */
  #messages: Message[] = [];
  #byId = new Map<string, Message>();
  #present = new Map<string, Person>();
  /** The space's automod rules as signed; null: none yet, so the default's. */
  #automod: SpaceAutomod | null = null;
  /** Messages the automod held or blocked, by id, until a moderator lets them through or takes them away. */
  #held = new Map<string, { message: Message; verdict: AutomodVerdict }>();
  /** Approvals heard, by message id: a message may come after its approval, and newcomers are handed them. */
  #approvals = new Map<string, Map<string, AutomodApproval>>();
  /** Rules signed by someone the roster doesn't trust yet (an admin whose roster hasn't come): tried again with each. */
  #waitingAutomod = new Map<string, SpaceAutomod>();
  #events = new Emitter<ChatEvent>();
  #off: () => void;

  private constructor(hub: Hub, space: Space, name: string) {
    this.hub = hub;
    this.space = space;
    this.room = space.chatRoom;
    this.#name = name;
    this.#roster = Roster.first(space.owner, space.kind);
    // Listen before joining: the room's kept packets come right after the join's answer.
    this.#off = hub.on((e) => this.#hubSaid(e));
  }

  /**
   * Joins `space`'s chat on `hub`, as `name`, and asks for what was missed. `options.roster` is a roster held from
   * before (kept from a `roster` event, say), believed where it is signed for the space's owner: the hub keeps only a
   * room's newest packets, so a roster said long ago may no longer be among them.
   */
  static async open(hub: Hub, space: Space, name: string, options: { roster?: Roster | null } = {}): Promise<SpaceChat> {
    const chat = new SpaceChat(hub, space, name);
    const held = options.roster;
    if (held && held.version > chat.#roster.version && held.trustedFor(space.owner)) chat.#roster = held.clone();
    try {
      await hub.join(chat.room, space.chatToken);
    } catch (err) {
      chat.#off();
      throw err;
    }
    chat.#greet(null, true);
    chat.#askSync();
    return chat;
  }

  /** Calls `fn` with everything that happens from now on. Answers the function that stops it. */
  on(fn: (e: ChatEvent) => void): () => void {
    return this.#events.on(fn);
  }

  /** The first thing that happens from now on that `pick` answers something for. */
  next<R>(pick: (e: ChatEvent) => R | undefined, ms?: number): Promise<R> {
    return this.#events.next(pick, ms);
  }

  /** The messages held, oldest first. */
  get messages(): Message[] {
    return [...this.#messages];
  }

  /** Who has said they are here. */
  get people(): Person[] {
    return [...this.#present.values()];
  }

  /** The roster believed now. */
  get roster(): Roster {
    return this.#roster.clone();
  }

  /** The name this install writes under. */
  get name(): string {
    return this.#name;
  }

  /** Writes under `name` from now on, and tells everyone here. */
  rename(name: string): void {
    this.#name = name.trim();
    this.#greet(null, false);
  }

  // --- the automod (automod/README.md) ----------------------------------------------------------------------------

  /** The space's automod rules: as its owner or an admin set them, else the default (on, standard). */
  get automod(): AutomodRules {
    return this.#automod?.rules ?? AUTOMOD_DEFAULT;
  }

  /** The messages the automod held or blocked, oldest first, with why: for a moderator to let through or take away. */
  get held(): { message: Message; verdict: AutomodVerdict }[] {
    return [...this.#held.values()].sort((a, b) => order(a.message, b.message));
  }

  /** Whether this install may review what the automod holds: the owner, and whoever may manage messages. */
  get mayReview(): boolean {
    return this.#exempt(this.#me);
  }

  /** Sets the space's automod rules for everyone in it, signed. Only the owner and admins can. */
  setAutomod(rules: AutomodRules): void {
    if (!this.#roster.canManage(this.#me)) throw new Error('not allowed: only the owner and admins set the automod');
    const next = SpaceAutomod.sign(this.room, rules, (this.#automod?.version ?? 0) + 1, this.hub.keys);
    this.#say({ t: 'automod', a: next.toJson() }, true, null);
    this.#takeAutomod(next);
  }

  /** Lets a held or blocked message through, for everyone: the owner, or one who manages messages above its writer. */
  approve(id: string): void {
    const h = this.#held.get(id);
    if (!h) throw new Error('no such held message');
    const a = AutomodApproval.sign(this.room, id, h.message.edited ?? 0, this.hub.keys);
    if (!a.countsFor(h.message.from, this.#roster)) throw new Error("not allowed: you can't let their messages through");
    this.#say({ t: 'amok', a: a.toJson() }, true, null);
    this.#takeApproval(a);
  }

  /** Whose messages the automod doesn't look at: the owner's, and those of whoever may manage messages. */
  #exempt(id: string): boolean {
    return this.#roster.isOwner(id) || this.#roster.can(id, 'manageMessages');
  }

  /** `name` as others are shown it: a stand-in where the automod finds it unfit. */
  #shownName(id: string, name: string): string {
    return id === this.#me || this.#exempt(id) || automodCheckName(name, this.automod).ok ? name : automodStandIn(id);
  }

  /** A message heard (or handed on): shown, or held for review. Answers whether it was new. */
  #consider(msg: Message): boolean {
    if (this.#byId.has(msg.id) || this.#held.has(msg.id)) return false;
    msg.name = this.#shownName(msg.from, msg.name);
    const verdict = this.#verdict(msg);
    if (verdict) {
      msg.automod = verdict;
      this.#held.set(msg.id, { message: msg, verdict });
      // The newest kept, as many as the chat keeps.
      while (this.#held.size > KEEP) this.#held.delete(this.#held.keys().next().value!);
      this.#events.emit({ type: 'held', message: msg, verdict });
      return true;
    }
    if (this.#add(msg)) this.#events.emit({ type: 'message', message: msg });
    return true;
  }

  /** Why `msg` is held or blocked; null where it is shown (its writer's own, a moderator's, let through, or fine). */
  #verdict(msg: Message): AutomodVerdict | null {
    if (msg.from === this.#me || this.#exempt(msg.from)) return null;
    for (const a of this.#approvals.get(msg.id)?.values() ?? []) {
      if (a.edited >= (msg.edited ?? 0) && a.countsFor(msg.from, this.#roster)) return null;
    }
    const v = automodCheck(automodText(msg), this.automod);
    return v.action === 'allow' ? null : v;
  }

  #release(id: string, by: string): void {
    const h = this.#held.get(id);
    if (!h) return;
    this.#held.delete(id);
    delete h.message.automod;
    this.#events.emit({ type: 'released', id, by });
    if (this.#add(h.message)) this.#events.emit({ type: 'message', message: h.message });
  }

  /**
   * Keeps an approval: one for each signer of a message (their newest), a few signers a message. Where the message is
   * here, only one that counts for its writer is kept, so nobody can stand in a moderator's way by approving first.
   */
  #takeApproval(a: AutomodApproval): void {
    const m = this.#byId.get(a.id) ?? this.#held.get(a.id)?.message;
    if (m && !a.countsFor(m.from, this.#roster)) return;
    const bySigner = this.#approvals.get(a.id) ?? new Map<string, AutomodApproval>();
    const had = bySigner.get(a.by);
    if (had && had.edited >= a.edited) return;
    bySigner.delete(a.by);
    bySigner.set(a.by, a);
    while (bySigner.size > SIGNERS_MOST) bySigner.delete(bySigner.keys().next().value!);
    this.#approvals.delete(a.id);
    this.#approvals.set(a.id, bySigner);
    while (this.#approvals.size > KEEP) this.#approvals.delete(this.#approvals.keys().next().value!);
    const h = this.#held.get(a.id);
    if (h && this.#verdict(h.message) === null) this.#release(a.id, a.by);
    // This install's own, held as it went: no longer marked.
    // This install's own, held as it went: no longer marked, and told so.
    const own = this.#byId.get(a.id);
    if (own && own.from === this.#me && own.automod && a.edited >= (own.edited ?? 0)) {
      delete own.automod;
      this.#events.emit({ type: 'released', id: a.id, by: a.by });
    }
  }

  /** What is held, looked at again: a new roster may make its writer, or whoever let it through, a moderator. */
  #lookAgain(by: string): void {
    for (const [id, h] of [...this.#held]) {
      const v = this.#verdict(h.message);
      if (v === null) this.#release(id, by);
      else h.verdict = h.message.automod = v;
    }
  }

  #takeAutomod(a: SpaceAutomod): void {
    this.#automod = a;
    for (const [by, w] of [...this.#waitingAutomod]) if (!newer(w, a)) this.#waitingAutomod.delete(by);
    this.#events.emit({ type: 'automod', rules: a.rules });
    // What the new rules let through is shown now.
    for (const [id, h] of [...this.#held]) {
      const v = this.#verdict(h.message);
      if (v === null) this.#release(id, a.by);
      else h.verdict = h.message.automod = v;
    }
  }

  get #me(): string {
    return this.hub.id;
  }

  #hubSaid(e: HubEvent): void {
    switch (e.type) {
      case 'roomPacket':
        if (e.room === this.room) this.#heard(e.from, e.payload);
        break;
      case 'roomWent':
        if (e.room === this.room) {
          this.#present.delete(e.id);
          this.#events.emit({ type: 'left', id: e.id });
        }
        break;
      case 'roomCame':
        // A newcomer is told who is here: once, to them alone.
        if (e.room === this.room) this.#greet(e.id, false);
        break;
      case 'closed':
        this.#events.emit({ type: 'closed', code: e.code });
        this.#off();
        break;
    }
  }

  #add(m: Message): boolean {
    if (this.#byId.has(m.id)) return false;
    this.#byId.set(m.id, m);
    // Mostly at the end: find the place from the back.
    let i = this.#messages.length;
    while (i > 0 && order(this.#messages[i - 1]!, m) > 0) i--;
    this.#messages.splice(i, 0, m);
    while (this.#messages.length > KEEP) this.#byId.delete(this.#messages.shift()!.id);
    return true;
  }

  #say(what: Json, keep: boolean, to: string | null): void {
    const sealed = seal(this.space.key, utf8(stringify(what)));
    if (to && !keep) this.hub.sendRoomTo(this.room, to, sealed);
    else this.hub.sendRoom(this.room, sealed, keep);
  }

  #greet(to: string | null, ask: boolean): void {
    const hi: Json = { t: 'hi', n: this.#name, a: false };
    if (ask) hi.q = true;
    try {
      this.#say(hi, false, to);
    } catch {
      // closed: nothing to greet
    }
  }

  #askSync(): void {
    const since = this.#messages.at(-1)?.at ?? 0;
    try {
      this.#say({ t: 'sync?', since, v: this.#roster.version, av: 0, pv: 0, amv: this.#automod?.version ?? 0 }, false, null);
    } catch {
      // closed
    }
  }

  /**
   * Writes `text` in the chat. Answers the message as sent. `options.embeds` are cards under the words ({@link
   * EmbedInput}); with them `text` may be empty. A card a reader would leave off is refused, as is a message too big for
   * one of the hub's packets.
   */
  async send(text: string, options: { replyTo?: string; thread?: string; embeds?: EmbedInput[] } = {}): Promise<Message> {
    const t = text.trim();
    const given = options.embeds ?? [];
    if (!t && !given.length) throw new Error('nothing to send');
    if (given.length > EMBEDS_MOST) throw new Error(`a message has ${EMBEDS_MOST} embeds at most`);
    given.forEach(checkEmbed);
    // As every reader will read them: trimmed and cut.
    const embeds = given.map((e) => embedOf(embedJson(e))).filter((e): e is Embed => e !== null);
    if (!this.#roster.can(this.#me, permToWrite(options.thread != null)))
      throw new Error(
        this.#roster.can(this.#me, 'comment')
          ? "not allowed: this space's roles let you comment, not post"
          : "not allowed: this space's roles don't let you write",
      );
    const draft: Message = { id: '', from: this.#me, name: this.#name, text: t, at: 0, edited: null, replyTo: null, thread: null, embeds, raw: {} };
    // What the automod would block isn't sent at all; what it would hold goes, and waits for a moderator.
    const verdict = this.#exempt(this.#me) ? null : automodCheck(automodText(draft), this.automod);
    if (verdict?.action === 'block') throw new Error(`blocked by the automod: ${verdict.reasons[0]!.category}`);
    const m: Message = {
      id: toHex(randomBytes(8)),
      from: this.#me,
      name: this.#name,
      text: [...t].slice(0, 4000).join(''),
      at: Date.now(),
      edited: null,
      replyTo: options.replyTo ?? null,
      thread: options.thread ?? null,
      embeds,
      raw: {},
    };
    m.raw = messageJson(m);
    if (verdict?.action === 'hold') m.automod = verdict;
    if (utf8(stringify(m.raw)).length > MESSAGE_MOST) throw new Error(`too big: a message is ${MESSAGE_MOST} bytes at most`);
    this.#say({ t: 'msg', ...messageJson(m) }, true, null);
    this.#add(m);
    return m;
  }

  /** Edits one of this install's own messages. */
  edit(id: string, text: string): void {
    const m = this.#byId.get(id);
    if (!m) throw new Error('no such message');
    if (m.from !== this.#me) throw new Error('not allowed: only its writer edits a message');
    // Changed into what the automod would block: not changed. Into what it would hold: changed, and held elsewhere.
    const verdict = this.#exempt(this.#me) ? null : automodCheck(automodText({ ...m, text: text.trim() }), this.automod);
    if (verdict?.action === 'block') throw new Error(`blocked by the automod: ${verdict.reasons[0]!.category}`);
    if (verdict?.action === 'hold') m.automod = verdict;
    const at = Date.now();
    m.text = text.trim();
    m.edited = at;
    this.#say({ t: 'edit', id, x: text.trim(), ed: at }, true, null);
  }

  /** Takes a message away: one's own, or anyone's below one with the right to manage messages. */
  delete(id: string): void {
    const m = this.#byId.get(id) ?? this.#held.get(id)?.message;
    const r = this.#roster;
    if (m && !(m.from === this.#me || r.isOwner(this.#me) || (r.can(this.#me, 'manageMessages') && r.outranks(this.#me, m.from))))
      throw new Error("not allowed: you can't delete that message");
    this.#say({ t: 'del', id }, true, null);
    this.#drop(id);
  }

  /** Says this install is typing, or stopped. */
  typing(on: boolean): void {
    this.#say({ t: 'typing', on }, false, null);
  }

  /** Signs and says a new roster, made by `change` from the one held. Only the owner and admins can. */
  updateRoster(change: (r: Roster) => void): Roster {
    if (!this.#roster.canManage(this.#me)) throw new Error('not allowed: only the owner and admins change the roles');
    const n = this.#roster.next();
    change(n);
    const signed = n.signedBy(this.hub.keys);
    if (!signed.trustedFor(this.space.owner)) throw new Error('not allowed: that roster would not be believed');
    this.#say({ t: 'roster', r: signed.toJson() }, true, null);
    this.#takeRoster(signed);
    return signed;
  }

  /** Bans `id` for good and puts them out now. */
  ban(id: string): void {
    if (!this.#roster.can(this.#me, 'ban') || !this.#roster.outranks(this.#me, id))
      throw new Error("not allowed: you can't ban them");
    this.updateRoster((r) => r.banned.add(id));
    this.#say({ t: 'kick', to: id }, false, null);
  }

  /** Lets `id` back in. */
  unban(id: string): void {
    this.updateRoster((r) => r.banned.delete(id));
  }

  /** Mutes `id` in the space's calls, for everyone (`on` false lifts it). Written in the roster: the owner and admins. */
  mute(id: string, on = true): void {
    if (!this.#roster.can(this.#me, 'muteOthers') || !this.#roster.outranks(this.#me, id))
      throw new Error("not allowed: you can't mute them");
    this.updateRoster((r) => (on ? r.muted.add(id) : r.muted.delete(id)));
  }

  /**
   * Says the roster held again, kept, so the hub keeps it among the room's newest packets for whoever joins later. The
   * hub keeps only so many (300 by default); in a busy space a keeper says it again now and then. It is the same signed
   * roster, so nobody holding it changes anything. Does nothing where no one has signed one yet.
   */
  announceRoster(): void {
    if (this.#roster.sig == null) return;
    this.#say({ t: 'roster', r: this.#roster.toJson() }, true, null);
  }

  /** Gives `id` a role (`moderator`, `member`, or one of the space's own). Admin is {@link SpaceChat.grantAdmin}. */
  setRole(id: string, role: string): void {
    if (role === Role.ADMIN) return this.grantAdmin(id);
    this.updateRoster((r) => {
      r.assigned.set(id, role);
      r.adminGrants.delete(id);
    });
  }

  /** Names `id` an admin: only the owner can. */
  grantAdmin(id: string): void {
    if (!this.#roster.isOwner(this.hub.keys.id)) throw new Error('not allowed: only the owner names admins');
    this.updateRoster((r) => r.grantAdmin(this.hub.keys, id));
  }

  /** Puts `id` out now; they can come back. */
  remove(id: string): void {
    if (!this.#roster.can(this.#me, 'removeMembers') || !this.#roster.outranks(this.#me, id))
      throw new Error("not allowed: you can't remove them");
    this.#say({ t: 'kick', to: id }, false, null);
  }

  /** Leaves the chat's room. */
  close(): void {
    this.#off();
    if (!this.hub.closed) this.hub.leave(this.room);
  }

  #drop(id: string): void {
    if (this.#held.delete(id)) {
      this.#events.emit({ type: 'deleted', id });
      return;
    }
    const m = this.#byId.get(id);
    if (!m) return;
    this.#byId.delete(id);
    const i = this.#messages.indexOf(m);
    if (i >= 0) this.#messages.splice(i, 1);
    this.#events.emit({ type: 'deleted', id });
  }

  #takeRoster(r: Roster): void {
    this.#roster = r;
    this.#events.emit({ type: 'roster', roster: r.clone() });
    // Rules from an admin this roster makes one, heard before it.
    let best: SpaceAutomod | null = null;
    for (const w of this.#waitingAutomod.values()) {
      if (w.trustedFor(this.room, r) && (!best || newer(w, best))) best = w;
    }
    const cur = this.#automod;
    if (best && (!cur || newer(best, cur))) this.#takeAutomod(best);
    else if (this.#held.size) this.#lookAgain(r.by ?? '');
  }

  /** Whether this install answers `asker`'s catching up: the lowest name of those here besides them. */
  #answers(asker: string): boolean {
    let lowest: string | null = null;
    for (const id of this.#present.keys()) if (id !== asker && (lowest === null || id < lowest)) lowest = id;
    return lowest === null || this.#me <= lowest;
  }

  #heard(from: string, payload: Uint8Array): void {
    const clear = openSealed(this.space.key, payload);
    if (!clear) return;
    let m: Json;
    try {
      m = JSON.parse(new TextDecoder().decode(clear));
    } catch {
      return;
    }
    if (!m || typeof m !== 'object') return;
    const me = this.#me;
    if (typeof m.to === 'string' && m.to !== me) return;
    const roster = this.#roster;
    if (roster.banned.has(from)) return;
    const can = (p: Perm) => roster.can(from, p);
    switch (m.t) {
      case 'typing':
        if (from !== me) this.#events.emit({ type: 'typing', id: from, on: m.on === true });
        break;
      case 'hi': {
        if (from === me) break;
        const p: Person = {
          id: from,
          name: this.#shownName(from, typeof m.n === 'string' ? m.n.trim() : ''),
          username: typeof m.u === 'string' ? m.u : null,
        };
        this.#present.set(from, p);
        this.#events.emit({ type: 'hello', person: p });
        if (m.q === true) this.#greet(from, false);
        break;
      }
      case 'msg': {
        const msg = messageOf(m, from);
        if (msg && can(permToWrite(msg.thread != null))) this.#consider(msg);
        break;
      }
      case 'hist':
        for (const j of Array.isArray(m.m) ? m.m : []) {
          if (!j || typeof j !== 'object' || typeof j.f !== 'string') continue;
          // The writer a history names is held to the roster as a live message's is.
          const msg = messageOf(j, j.f);
          if (msg && roster.can(j.f, permToWrite(msg.thread != null))) this.#consider(msg);
        }
        break;
      case 'edit': {
        const { id, x, ed } = m;
        if (typeof id !== 'string' || typeof x !== 'string' || !isCount(ed)) break;
        const held = this.#held.get(id);
        if (held && held.message.from === from) {
          // Held, and changed: let through where it is fine now.
          held.message.text = x.trim();
          held.message.edited = ed;
          const v = this.#verdict(held.message);
          if (v === null) this.#release(id, from);
          else held.verdict = held.message.automod = v;
          break;
        }
        const msg = this.#byId.get(id);
        if (msg && msg.from === from) {
          msg.text = x.trim();
          msg.edited = ed;
          const v = this.#verdict(msg);
          if (v) {
            // Changed into what the automod holds: taken out of sight until a moderator lets it through.
            this.#drop(id);
            msg.automod = v;
            this.#held.set(id, { message: msg, verdict: v });
            this.#events.emit({ type: 'held', message: msg, verdict: v });
          } else {
            this.#events.emit({ type: 'edited', id, text: x.trim() });
          }
        }
        break;
      }
      case 'del': {
        if (typeof m.id !== 'string') break;
        const msg = this.#byId.get(m.id) ?? this.#held.get(m.id)?.message;
        if (msg && (msg.from === from || roster.isOwner(from) || (can('manageMessages') && roster.outranks(from, msg.from))))
          this.#drop(m.id);
        break;
      }
      case 'roster': {
        const r = Roster.fromJson(m.r);
        if (r && r.version > roster.version && r.trustedFor(this.space.owner)) this.#takeRoster(r);
        break;
      }
      case 'kick':
        if (m.to === me && can('removeMembers') && roster.outranks(from, me)) {
          this.#events.emit({ type: 'removed', banned: roster.banned.has(me) });
          this.close();
        }
        break;
      case 'sync?':
        if (from !== me) this.#answerSync(from, m, roster);
        break;
      case 'automod': {
        const a = SpaceAutomod.fromJson(m.a);
        const cur = this.#automod;
        // Two admins writing the same version at once: the one whose signature sorts last, on every device alike.
        if (!a || (cur && !newer(a, cur))) break;
        if (a.trustedFor(this.room, roster)) this.#takeAutomod(a);
        else {
          // One for each signer, their newest, a few signers: nobody's own rules keep an admin's out.
          const had = this.#waitingAutomod.get(a.by);
          if (had && !newer(a, had)) break;
          this.#waitingAutomod.delete(a.by);
          this.#waitingAutomod.set(a.by, a);
          while (this.#waitingAutomod.size > SIGNERS_MOST) this.#waitingAutomod.delete(this.#waitingAutomod.keys().next().value!);
        }
        break;
      }
      case 'amok': {
        const a = AutomodApproval.fromJson(m.a);
        if (a && a.by === from && a.signedIn(this.room)) this.#takeApproval(a);
        break;
      }
      case 'amoks':
        // Approvals handed on with a history: each signed by its moderator, whoever passes it.
        for (const j of Array.isArray(m.a) ? m.a.slice(0, ANSWER_MOST) : []) {
          const a = AutomodApproval.fromJson(j);
          if (a && a.signedIn(this.room)) this.#takeApproval(a);
        }
        break;
    }
  }

  #answerSync(from: string, m: Json, roster: Roster): void {
    if (this.#answers(from)) {
      const since = isCount(m.since) ? m.since : 0;
      const have = Array.isArray(m.have) ? new Set(m.have.filter((x): x is string => typeof x === 'string')) : null;
      const fromAt = isCount(m.from) ? m.from : 0;
      const known = [...this.#messages, ...[...this.#held.values()].map((h) => h.message)].sort(order);
      const all = known.filter((x) =>
        have === null ? x.at > since : (x.at >= fromAt || x.at > since) && !have.has(x.id.slice(0, 12)),
      );
      const missed = all.slice(Math.max(0, all.length - ANSWER_MOST)).map(stored);
      // In lots that fit one packet of the relay's 64 KB.
      let lot: Json[] = [];
      let size = 0;
      for (const x of missed) {
        const n = utf8(stringify(x)).length;
        if (size + n > 48_000 && lot.length) {
          this.#say({ t: 'hist', to: from, m: lot }, false, from);
          lot = [];
          size = 0;
        }
        size += n;
        lot.push(x);
      }
      if (lot.length) this.#say({ t: 'hist', to: from, m: lot }, false, from);
      // The approvals of what was handed on, after it: an older build has no case for `amoks` and passes over it.
      const ids = new Set(missed.map((x) => x.id as string));
      const approvals = [...this.#approvals.values()].flatMap((m) => [...m.values()]).filter((a) => ids.has(a.id)).map((a) => a.toJson());
      for (let i = 0; i < approvals.length; i += APPROVALS_AT_ONCE) this.#say({ t: 'amoks', to: from, a: approvals.slice(i, i + APPROVALS_AT_ONCE) }, false, from);
    }
    const am = this.#automod;
    if (am && (!Number.isInteger(m.amv) || am.version > (m.amv as number))) this.#say({ t: 'automod', to: from, a: am.toJson() }, false, from);
    if (roster.sig && (!Number.isInteger(m.v) || roster.version > (m.v as number)))
      this.#say({ t: 'roster', to: from, r: roster.toJson() }, false, from);
  }
}
