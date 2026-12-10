/**
 * A space's roles, signed by its owner or an admin (`lib/voice/roles.dart`, `core/src/roster.rs`): who may write,
 * moderate, remove and ban. Every device enforces what the roster says of what it hears, since the relay checks none
 * of it; a roster is believed only where its signature checks out and its signer may manage the space.
 */
import { type Keys, fromHex, idOf, toHex, utf8, verify } from './crypto.ts';
import { sortedMap, stringify } from './json.ts';
import type { SpaceKind } from './space.ts';

/** What a role lets someone do. The order is the app's, and is the order a role's list is written in. */
export const PERMS = [
  'speak',
  'video',
  'chat',
  'invite',
  'muteOthers',
  'removeMembers',
  'ban',
  'manageMessages',
  'uploadFiles',
  'manageFiles',
  // Writes under a post, in its thread, without starting one: a feed where leaders post and everyone comments. Send
  // messages (chat) covers it, so a role with chat need not name it; new permissions go at the end.
  'comment',
] as const;

export type Perm = (typeof PERMS)[number];

export function isPerm(s: string): s is Perm {
  return (PERMS as readonly string[]).includes(s);
}

/** The permissions a space of `kind` has. */
export function permsOf(kind: SpaceKind): Set<Perm> {
  return new Set(PERMS.filter((p) => kind === 'files' || (p !== 'uploadFiles' && p !== 'manageFiles')));
}

/** What writing takes: comment in a thread, chat anywhere else. */
export function permToWrite(inThread: boolean): Perm {
  return inThread ? 'comment' : 'chat';
}

/** A role. */
export class Role {
  static readonly ADMIN = 'admin';
  static readonly MODERATOR = 'moderator';
  static readonly MEMBER = 'member';

  id: string;
  name: string;
  perms: Set<Perm>;
  /** Permissions from a newer build, kept as they came. */
  extra: string[];
  /** Higher outranks lower. */
  rank: number;
  /** `#rrggbb`. */
  color: string | null;
  /** Anything else a newer build wrote, kept so its signature still checks out. */
  rest: Map<string, unknown>;

  constructor(init: {
    id: string;
    name: string;
    rank: number;
    perms: Iterable<Perm>;
    extra?: string[];
    color?: string | null;
    rest?: Map<string, unknown>;
  }) {
    this.id = init.id;
    this.name = init.name;
    this.rank = init.rank;
    this.perms = new Set(init.perms);
    this.extra = init.extra ?? [];
    this.color = init.color ?? null;
    this.rest = init.rest ?? new Map();
  }

  /** Admin, Moderator and Member, as a new space has them. */
  static defaultsFor(kind: SpaceKind): Role[] {
    const files = kind === 'files';
    const moderator: Perm[] = ['speak', 'video', 'chat', 'invite', 'muteOthers', 'removeMembers', 'manageMessages'];
    const member: Perm[] = ['speak', 'video', 'chat', 'invite'];
    if (files) {
      moderator.push('uploadFiles', 'manageFiles');
      member.push('uploadFiles');
    }
    return [
      // Send messages covers comment, so the admins' role doesn't name it: a new space's roster reads as it did.
      new Role({ id: Role.ADMIN, name: 'Admin', rank: 30, perms: [...permsOf(kind)].filter((p) => p !== 'comment') }),
      new Role({ id: Role.MODERATOR, name: 'Moderator', rank: 20, perms: moderator }),
      new Role({ id: Role.MEMBER, name: 'Member', rank: 10, perms: member }),
    ];
  }

  /** As written into a roster: unknown fields first, then id, name, permissions in the app's order, rank, colour. */
  toJson(): Map<string, unknown> {
    const m = new Map<string, unknown>();
    for (const [k, v] of this.rest) if (v !== null && v !== undefined) m.set(k, v);
    m.delete('id');
    m.delete('n');
    m.delete('p');
    m.delete('r');
    m.delete('c');
    m.set('id', this.id);
    m.set('n', this.name);
    m.set('p', [...PERMS.filter((p) => this.perms.has(p)), ...this.extra]);
    m.set('r', this.rank);
    if (this.color) m.set('c', this.color);
    return m;
  }

  static fromJson(j: unknown): Role | null {
    if (!j || typeof j !== 'object' || Array.isArray(j)) return null;
    const o = j as Record<string, unknown>;
    if (typeof o.id !== 'string' || typeof o.n !== 'string' || !Number.isInteger(o.r) || !Array.isArray(o.p)) return null;
    const names = (o.p as unknown[]).map((p) => (typeof p === 'string' ? p : JSON.stringify(p)));
    const c = typeof o.c === 'string' && /^#[0-9a-fA-F]{6}$/.test(o.c) ? o.c.toLowerCase() : null;
    const rest = new Map<string, unknown>();
    for (const [k, v] of Object.entries(o)) if (!['id', 'n', 'p', 'r', 'c'].includes(k)) rest.set(k, v);
    return new Role({
      id: o.id,
      name: o.n,
      rank: o.r as number,
      perms: names.filter(isPerm),
      extra: names.filter((p) => !isPerm(p)),
      color: c,
      rest,
    });
  }

  /** For `JSON.stringify`. */
  toJSON(): Record<string, unknown> {
    return JSON.parse(stringify(this.toJson()));
  }

  clone(): Role {
    return new Role({ ...this, perms: new Set(this.perms), extra: [...this.extra], rest: new Map(this.rest) });
  }
}

/** A space's roster: its roles, who holds which, who is banned or muted, and the signature that makes it believed. */
export class Roster {
  /** The owner's public key (33 bytes as hex); empty for a space with no owner. */
  owner: string;
  /** Only a higher version replaces one held. */
  version: number;
  roles: Role[];
  /** Name → role id. */
  assigned: Map<string, string>;
  /** Name → the owner's signature naming them admin (128 hex). */
  adminGrants: Map<string, string>;
  banned: Set<string>;
  muted: Set<string>;
  /** The role of anyone not assigned one. */
  newcomer: string;
  by: string | null;
  byKey: string | null;
  sig: string | null;

  constructor(init: {
    owner: string;
    version?: number;
    roles?: Role[];
    assigned?: Map<string, string>;
    adminGrants?: Map<string, string>;
    banned?: Iterable<string>;
    muted?: Iterable<string>;
    newcomer?: string;
    by?: string | null;
    byKey?: string | null;
    sig?: string | null;
  }) {
    this.owner = init.owner;
    this.version = init.version ?? 0;
    this.roles = init.roles ?? [];
    this.assigned = init.assigned ?? new Map();
    this.adminGrants = init.adminGrants ?? new Map();
    this.banned = new Set(init.banned ?? []);
    this.muted = new Set(init.muted ?? []);
    this.newcomer = init.newcomer ?? Role.MEMBER;
    this.by = init.by ?? null;
    this.byKey = init.byKey ?? null;
    this.sig = init.sig ?? null;
  }

  /** A new space's roster: the default roles, nobody assigned. */
  static first(owner: string, kind: SpaceKind): Roster {
    return new Roster({ owner, roles: Role.defaultsFor(kind) });
  }

  #ownerId(): string {
    try {
      return idOf(fromHex(this.owner));
    } catch {
      return '';
    }
  }

  get hasOwner(): boolean {
    return this.owner !== '';
  }

  isOwner(id: string): boolean {
    return this.hasOwner && id === this.#ownerId();
  }

  #roles(): Role[] {
    return this.roles.length ? this.roles : Role.defaultsFor('voice');
  }

  roleById(id: string): Role | null {
    return this.#roles().find((r) => r.id === id) ?? null;
  }

  /** The message an owner signs to name `id` an admin. */
  static grantMessage(owner: string, id: string): Uint8Array {
    return utf8(`ghost-hangout admin|${owner}|${id}`);
  }

  #granted(id: string): boolean {
    const g = this.adminGrants.get(id);
    if (!g || !this.hasOwner) return false;
    try {
      return verify(fromHex(this.owner), Roster.grantMessage(this.owner, id), fromHex(g));
    } catch {
      return false;
    }
  }

  /** The role `id` holds. */
  roleOf(id: string): Role {
    const defaults = Role.defaultsFor('voice');
    if (this.isOwner(id)) return this.roleById(Role.ADMIN) ?? defaults[0]!;
    let named = this.assigned.get(id) ?? this.newcomer;
    if (named === Role.ADMIN && !this.#granted(id)) {
      named = this.newcomer === Role.ADMIN ? Role.MEMBER : this.newcomer;
    }
    return this.roleById(named) ?? this.roleById(Role.MEMBER) ?? defaults[2]!;
  }

  /** Whether `id` may do `p`. */
  can(id: string, p: Perm): boolean {
    if (this.isOwner(id)) return true;
    if (this.banned.has(id)) return false;
    if (p === 'speak' && this.muted.has(id)) return false;
    const perms = this.hasOwner ? this.roleOf(id).perms : Role.defaultsFor('voice')[2]!.perms;
    // Whoever may send messages may comment.
    return perms.has(p) || (p === 'comment' && perms.has('chat'));
  }

  /** Whether `id` may change the roster. */
  canManage(id: string): boolean {
    return this.isOwner(id) || (this.hasOwner && this.roleOf(id).id === Role.ADMIN);
  }

  /** Whether `actor` is above `target`. */
  outranks(actor: string, target: string): boolean {
    if (actor === target || this.isOwner(target)) return false;
    if (this.isOwner(actor)) return true;
    return this.roleOf(actor).rank > this.roleOf(target).rank;
  }

  #body(): Map<string, unknown> {
    return new Map<string, unknown>([
      ['o', this.owner],
      ['v', this.version],
      ['roles', this.roles.map((r) => r.toJson())],
      ['a', sortedMap(this.assigned)],
      ['g', sortedMap(this.adminGrants)],
      ['b', [...this.banned].sort()],
      ['m', [...this.muted].sort()],
      ['n', this.newcomer],
    ]);
  }

  /** What is signed: `ghost-hangout roster|` and the roster as JSON, its signer in it. */
  signedBytes(): Uint8Array {
    const b = this.#body();
    b.set('by', this.by);
    b.set('k', this.byKey);
    return utf8(`ghost-hangout roster|${stringify(b)}`);
  }

  /** As said in a space's chat, ready for {@link stringify} (or `JSON.parse(stringify(…))` for a plain object). */
  toJson(): Map<string, unknown> {
    const b = this.#body();
    b.set('by', this.by);
    b.set('k', this.byKey);
    b.set('s', this.sig);
    return b;
  }

  /** For `JSON.stringify`: the same object, in the same order, as a plain object. */
  toJSON(): Record<string, unknown> {
    return JSON.parse(stringify(this.toJson()));
  }

  static fromJson(j: unknown): Roster | null {
    if (!j || typeof j !== 'object' || Array.isArray(j)) return null;
    const o = j as Record<string, unknown>;
    if (typeof o.o !== 'string' || !Number.isInteger(o.v)) return null;
    const str = (v: unknown) => (typeof v === 'string' ? v : JSON.stringify(v));
    const strs = (v: unknown) =>
      new Map<string, string>(
        v && typeof v === 'object' && !Array.isArray(v) ? Object.entries(v).map(([k, x]) => [k, str(x)]) : [],
      );
    const set = (v: unknown) => new Set<string>(Array.isArray(v) ? v.map(str) : []);
    const opt = (v: unknown) => (typeof v === 'string' ? v : null);
    return new Roster({
      owner: o.o,
      version: o.v as number,
      roles: Array.isArray(o.roles) ? o.roles.map(Role.fromJson).filter((r): r is Role => r !== null) : [],
      assigned: strs(o.a),
      adminGrants: strs(o.g),
      banned: set(o.b),
      muted: set(o.m),
      newcomer: typeof o.n === 'string' ? o.n : Role.MEMBER,
      by: opt(o.by),
      byKey: opt(o.k),
      sig: opt(o.s),
    });
  }

  /** Whether this roster is to be believed for a space owned by `owner`. */
  trustedFor(owner: string): boolean {
    if (!owner || this.owner !== owner) return false;
    if (!this.by || !this.byKey || !this.sig) return false;
    let k: Uint8Array, s: Uint8Array;
    try {
      k = fromHex(this.byKey);
      s = fromHex(this.sig);
    } catch {
      return false;
    }
    if (idOf(k) !== this.by || !verify(k, this.signedBytes(), s) || !this.canManage(this.by)) return false;
    for (const [id, r] of this.assigned) if (r === Role.ADMIN && !this.#granted(id)) return false;
    const oid = this.#ownerId();
    if (this.banned.has(oid) || this.muted.has(oid)) return false;
    return this.roleById(Role.ADMIN) !== null && this.roleById(this.newcomer) !== null && this.newcomer !== Role.ADMIN;
  }

  clone(): Roster {
    return new Roster({
      ...this,
      roles: this.roles.map((r) => r.clone()),
      assigned: new Map(this.assigned),
      adminGrants: new Map(this.adminGrants),
      banned: new Set(this.banned),
      muted: new Set(this.muted),
    });
  }

  /** The next version, unsigned: change what you like, then {@link Roster.signedBy}. */
  next(): Roster {
    const n = this.clone();
    n.version = this.version + 1;
    n.by = n.byKey = n.sig = null;
    return n;
  }

  /** This roster signed by `keys`. */
  signedBy(keys: Keys): Roster {
    const r = this.clone();
    r.by = keys.id;
    r.byKey = keys.publicHex;
    r.sig = null;
    r.sig = toHex(keys.sign(r.signedBytes()));
    return r;
  }

  /** Names `id` an admin: only the owner can. */
  grantAdmin(owner: Keys, id: string): void {
    this.adminGrants.set(id, toHex(owner.sign(Roster.grantMessage(this.owner, id))));
    this.assigned.set(id, Role.ADMIN);
  }
}
