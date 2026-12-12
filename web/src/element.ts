/**
 * `<uplink-chat>`: a space's chat on any page, in one tag.
 *
 * ```html
 * <script src="https://satellite.im/sdk/uplink-chat.js" defer></script>
 * <uplink-chat space="https://satellite.im/join/#…"></uplink-chat>
 * ```
 *
 * Attributes: `space` (the space's link), `name` (who the visitor is, where the page knows; otherwise they are asked
 * before they first write), `hub` (a relay's hub, where not the one the link names), `theme` (`auto`, `dark`,
 * `light`), `mode` (`chat`; `live` for one line a message, as beside a stream; `feed` for posts, each with its
 * comments a click away), `header` (`off` to leave out the top). A message's thread opens under it in every mode but
 * `live`; in a feed a post's thread is its comments, and a role with the `comment` permission (not `chat`) writes
 * there and nowhere else: leaders post, everyone comments. Each visitor gets a key of their own, kept in this site's storage, so a ban holds on them and their messages
 * stay theirs to edit; a page that knows its users can hand one in by setting the `keys` property instead.
 *
 * The page is trusted with its visitors: its scripts can write as them and reach the key this site keeps. Put the chat
 * only on a page whose every script you trust.
 *
 * Events: `uplink-ready` (`detail: { id, space }`), `uplink-message` (`detail: { message }`), `uplink-error`
 * (`detail: { error }`), and `uplink-embed` (`detail: { message, embed, index, action, link }`) when a card in a message
 * or one of its buttons is clicked: cancel it (`preventDefault()`) to open the thing in the page's own screens, from
 * the card's `kind` and `data`; otherwise its `https://` link opens in a new tab. `renderEmbed` draws a page's own cards.
 */
import type { ChatEvent, Message, Person } from '../../js/src/chat.ts';
import { SpaceChat } from '../../js/src/chat.ts';
import type { Embed, EmbedInput } from '../../js/src/embed.ts';
import { Keys, randomBytes, toHex } from '../../js/src/crypto.ts';
import { Hub } from '../../js/src/hub.ts';
import { Roster } from '../../js/src/roster.ts';
import { Space } from '../../js/src/space.ts';
import { el, icon, type IconName, storage } from './dom.ts';
import * as model from './model.ts';
import { css } from './style.ts';

const KEY_STORE = 'uplink-chat:key';
/** A visitor's name, by the id it belongs to. */
const nameStore = (id: string) => `uplink-chat:name:${id}`;
const rosterStore = (room: string) => `uplink-chat:roster:${room}`;
/** How many messages are drawn at first, and how many more each "Show earlier" adds. */
const PAGE = 300;
const TYPING_EVERY = 3000;

type State = 'idle' | 'connecting' | 'open' | 'retrying' | 'replaced' | 'removed' | 'banned' | 'broken';

function errorText(err: unknown): string {
  const said = err instanceof Error ? err.message : String(err);
  return model.automodRefusal(said) ?? said;
}

/** What `uplink-embed` says: the message, which of its cards, the button clicked (null for the card itself) and the link. */
export interface EmbedClick {
  message: Message;
  embed: Embed;
  index: number;
  action: Embed['actions'][number] | null;
  /** What opens where the page doesn't cancel the event: the button's link, else the card's; null where neither. */
  link: string | null;
}

/** Draws a card the page's own way; null or undefined leaves it to the chat. */
export type EmbedRenderer = (embed: Embed, message: Message, index: number) => Node | null | undefined;

export class UplinkChat extends HTMLElement {
  static observedAttributes = ['space', 'hub', 'name', 'mode'];

  readonly #root: ShadowRoot;
  #keys: Keys | null = null;
  #space: Space | null = null;
  #hub: Hub | null = null;
  #chat: SpaceChat | null = null;
  #roster: Roster | null = null;
  #state: State = 'idle';
  #problem = '';
  #gen = 0;
  #tries = 0;
  #retry: ReturnType<typeof setTimeout> | undefined;
  #typingTimer: ReturnType<typeof setTimeout> | undefined;
  #drawSoon = false;
  readonly #mark = toHex(randomBytes(2));
  readonly #store = new model.Store(2000);
  /** What the last connection's chat held, for the next one's: so a message's id stays its first writer's. */
  #held: Message[] = [];
  readonly #typing = new model.Typing();
  #people = new Map<string, Person>();
  #shown = PAGE;
  #replyTo: string | null = null;
  /** The message whose thread is open over the list (a feed's post, with its comments); null for the list. */
  #thread: string | null = null;
  /** The message to bring into view once the list is drawn: the one whose thread was just shut. */
  #reveal: string | null = null;
  #editing: string | null = null;
  #renaming = false;
  #sentTyping = 0;
  #unseen = 0;
  #error = '';
  readonly #rowEls = new Map<string, HTMLElement>();
  readonly #ui: {
    title: HTMLElement;
    here: HTMLElement;
    open: HTMLAnchorElement;
    status: HTMLElement;
    bar: HTMLElement;
    barText: HTMLElement;
    list: HTMLElement;
    typing: HTMLElement;
    pill: HTMLButtonElement;
    composer: HTMLElement;
  };
  readonly #wake = () => {
    if (this.#state === 'retrying') this.#start();
  };

  constructor() {
    super();
    this.#root = this.attachShadow({ mode: 'open' });
    const style = el('style', { textContent: css });
    const title = el('b');
    const here = el('span', { class: 'here' });
    const open = el('a', { class: 'open', target: '_blank', rel: 'noopener', textContent: 'Open in Uplink' });
    open.prepend(icon('open'));
    const status = el('div', { class: 'status', hidden: true });
    status.setAttribute('role', 'status');
    const back = el('button', { class: 'back', textContent: 'Back' });
    back.prepend(icon('back'));
    back.addEventListener('click', () => this.#shut());
    const barText = el('span');
    const bar = el('div', { class: 'threadbar', hidden: true }, back, barText);
    const list = el('div', { class: 'list' });
    list.setAttribute('role', 'log');
    list.setAttribute('aria-live', 'polite');
    list.addEventListener('scroll', () => {
      if (this.#atBottom()) this.#seen();
    });
    list.addEventListener('click', (e) => this.#listClick(e));
    const typing = el('div', { class: 'typing' });
    typing.setAttribute('aria-live', 'polite');
    const pill = el('button', { class: 'pill', hidden: true });
    pill.addEventListener('click', () => this.#toBottom());
    const composer = el('div', { class: 'composer' });
    this.#ui = { title, here, open, status, bar, barText, list, typing, pill, composer };
    this.#root.append(
      style,
      el(
        'div',
        { class: 'frame' },
        el('header', {}, el('div', { class: 'title' }, title, here), open),
        status,
        bar,
        el('div', { class: 'body' }, list, pill),
        typing,
        composer,
      ),
    );
  }

  /** The library's chat, once open: everything the SDK can do, for a page that wants more. */
  get chat(): SpaceChat | null {
    return this.#chat;
  }

  /**
   * The key this visitor writes as, handed in by the page; one kept in this site's storage otherwise. It is set, never
   * read back from here: who a visitor is, is in `uplink-ready`'s `id`.
   */
  set keys(k: Keys | string | null) {
    const keys = typeof k === 'string' ? Keys.fromHex(k.trim()) : k;
    if (keys?.id === this.#keys?.id) return;
    this.#keys = keys;
    if (this.isConnected) this.#start();
  }

  #renderEmbed: EmbedRenderer | null = null;

  /**
   * Draws cards the page's own way: called for each card in each message; a Node is shown in the card's place (clicks
   * in it are the page's), null or undefined leaves it to the chat's own card.
   */
  get renderEmbed(): EmbedRenderer | null {
    return this.#renderEmbed;
  }

  set renderEmbed(fn: EmbedRenderer | null) {
    this.#renderEmbed = fn;
    this.#rowEls.clear();
    if (this.isConnected) this.#draw();
  }

  /**
   * Writes `text` as this visitor; `options.embeds` are cards under it (the page's own key, as a bot posts them), and
   * `options.thread` puts it in the thread of the message with that id (a comment on a feed's post).
   */
  async send(text: string, options: { replyTo?: string; thread?: string; embeds?: EmbedInput[] } = {}): Promise<Message> {
    const chat = this.#chat;
    if (!chat) throw new Error('not connected yet');
    const m = await chat.send(text, options);
    this.#took(m);
    return m;
  }

  /** Connects again now. */
  reconnect(): void {
    this.#start();
  }

  connectedCallback(): void {
    window.addEventListener('online', this.#wake);
    document.addEventListener('visibilitychange', this.#wake);
    this.#start();
  }

  disconnectedCallback(): void {
    window.removeEventListener('online', this.#wake);
    document.removeEventListener('visibilitychange', this.#wake);
    this.#stop('idle');
  }

  attributeChangedCallback(name: string, old: string | null, now: string | null): void {
    if (old === now || !this.isConnected) return;
    if (name === 'space' || name === 'hub') this.#start();
    else if (name === 'name') {
      const n = model.cleanName(now ?? '');
      if (n && this.#chat) this.#chat.rename(n);
      this.#drawComposer();
    } else if (name === 'mode') {
      this.#thread = null;
      this.#replyTo = null;
      this.#fresh();
      this.#drawBar();
      this.#drawComposer();
    }
  }

  // ——— Connecting ———

  #storedKeys(): Keys {
    const s = storage();
    const kept = s?.getItem(KEY_STORE);
    if (kept) {
      try {
        return Keys.fromHex(kept);
      } catch {
        // not a key: make another
      }
    }
    const k = Keys.generate();
    s?.setItem(KEY_STORE, k.scalarHex);
    return k;
  }

  #storedRoster(space: Space): Roster | null {
    try {
      const j = storage()?.getItem(rosterStore(space.chatRoom));
      return j ? Roster.fromJson(JSON.parse(j)) : null;
    } catch {
      return null;
    }
  }

  /**
   * Keeps the roster in this site's storage, so a visitor who comes back holds the owner's from the start and an admin
   * removed since can't pass off a roster of their own. Never in place of a newer one another tab kept: this one may have
   * heard only the admin's.
   */
  #keepRoster(space: Space, r: Roster): void {
    try {
      const kept = this.#storedRoster(space);
      if (!r.sig || (kept?.trustedIn(space.owner, space.chatRoom) && !r.replaces(kept))) return;
      storage()?.setItem(rosterStore(space.chatRoom), JSON.stringify(r));
    } catch {
      // full or shut: it is only a head start
    }
  }

  /** The name the page gave, or the one this visitor chose; empty where they haven't. */
  #name(): string {
    return (
      model.cleanName(this.getAttribute('name') ?? '') ||
      model.cleanName(storage()?.getItem(nameStore(this.#me())) ?? '') ||
      this.#memoName
    );
  }

  #stop(state: State): void {
    this.#gen++;
    clearTimeout(this.#retry);
    const chat = this.#chat;
    const hub = this.#hub;
    if (chat) this.#held = chat.messages;
    this.#chat = null;
    this.#hub = null;
    chat?.close();
    hub?.close();
    this.#people.clear();
    this.#setState(state);
  }

  async #start(): Promise<void> {
    this.#stop('connecting');
    const gen = this.#gen;
    const link = this.getAttribute('space')?.trim() ?? '';
    let space: Space;
    try {
      space = Space.fromLink(link);
    } catch {
      this.#problem = link ? "That isn't a space's link." : 'No space yet: set space="…" to a space’s link.';
      this.#setState('broken');
      return;
    }
    if (this.#space?.chatRoom !== space.chatRoom) {
      this.#store.clear();
      this.#held = [];
      this.#rowEls.clear();
      this.#ui.list.replaceChildren();
      this.#roster = null;
      this.#shown = PAGE;
      this.#thread = null;
      this.#drawBar();
    }
    this.#space = space;
    this.#roster ??= this.#storedRoster(space);
    this.#ui.title.textContent = space.name;
    this.#ui.title.title = space.name;
    this.#ui.open.href = space.link;
    this.#draw(true);
    try {
      this.#keys ??= this.#storedKeys();
      const url = model.hubFor(space.relay, this.getAttribute('hub'));
      const hub = await Hub.connect(url, this.#keys, model.deviceLabel(location.host, this.#mark));
      if (gen !== this.#gen) return void hub.close();
      this.#hub = hub;
      const chat = await SpaceChat.open(hub, space, this.#name(), { roster: this.#roster, messages: this.#held });
      if (gen !== this.#gen) {
        chat.close();
        hub.close();
        return;
      }
      this.#chat = chat;
      this.#roster = chat.roster;
      this.#tries = 0;
      chat.on((e) => this.#heard(e, gen));
      // What it heard as it opened, before anyone listened: gone, edited, new.
      const now = chat.messages;
      const ids = new Set(now.map((m) => m.id));
      for (const m of this.#held) if (!ids.has(m.id)) this.#store.drop(m.id, m.from);
      for (const m of now) if (!this.#store.add(m) && m.edited !== null) this.#store.edit(m.id, m.from, m.text, m.edited);
      for (const p of chat.people) this.#people.set(p.id, p);
      this.#setState(this.#roster.banned.has(hub.id) ? 'banned' : 'open');
      this.dispatchEvent(new CustomEvent('uplink-ready', { detail: { id: hub.id, space: space.name } }));
    } catch (err) {
      if (gen !== this.#gen) return;
      this.#problem = errorText(err);
      this.dispatchEvent(new CustomEvent('uplink-error', { detail: { error: this.#problem } }));
      this.#later();
    }
  }

  #later(): void {
    this.#stop('retrying');
    this.#retry = setTimeout(() => this.#start(), model.backoff(this.#tries++));
  }

  #heard(e: ChatEvent, gen: number): void {
    if (gen !== this.#gen) return;
    switch (e.type) {
      case 'message':
        this.#typing.set(e.message.from, false);
        this.#took(e.message);
        this.dispatchEvent(new CustomEvent('uplink-message', { detail: { message: e.message } }));
        break;
      case 'edited':
        if (this.#store.edit(e.id, e.from, e.text)) this.#draw();
        break;
      case 'deleted':
        if (this.#store.drop(e.id, e.from)) this.#dropped(e.id);
        break;
      case 'released':
        // One's own, let through by a moderator: no longer marked held.
        if (this.#store.released(e.id)) this.#draw();
        break;
      case 'hello':
        this.#people.set(e.person.id, e.person);
        this.#drawTop();
        break;
      case 'left':
        this.#people.delete(e.id);
        this.#typing.set(e.id, false);
        this.#drawTop();
        this.#drawTyping();
        break;
      case 'typing':
        this.#typing.set(e.id, e.on);
        this.#drawTyping();
        break;
      case 'roster': {
        this.#roster = e.roster;
        if (this.#space) this.#keepRoster(this.#space, e.roster);
        const me = this.#hub?.id ?? '';
        if (this.#state === 'open' && e.roster.banned.has(me)) this.#setState('banned');
        else if (this.#state === 'banned' && !e.roster.banned.has(me)) this.#setState('open');
        this.#draw(true);
        this.#drawComposer();
        break;
      }
      case 'removed':
        this.#stop(e.banned ? 'banned' : 'removed');
        break;
      case 'closed':
        if (e.code === 4409) this.#stop('replaced');
        else this.#later();
        break;
    }
  }

  #took(m: Message): void {
    if (!this.#store.add(m)) return;
    const mine = m.from === this.#hub?.id;
    const here = this.#inView(m);
    if (here && !mine && !this.#atBottom()) this.#unseen++;
    this.#draw(here && mine);
  }

  /** A message gone: out of the composer's way, and its thread shut where it was open. */
  #dropped(id: string): void {
    if (this.#replyTo === id) this.#replyTo = null;
    if (this.#editing === id) this.#editing = null;
    if (this.#thread === id) this.#shut();
    else this.#draw();
    this.#drawComposer();
  }

  /** Whether `m` is in what the list shows now: the open thread, or the list. */
  #inView(m: Message): boolean {
    if (this.#thread) return m.id === this.#thread || m.thread === this.#thread;
    return model.inMain(m, (id) => !!this.#store.get(id), this.#feed());
  }

  #feed(): boolean {
    return this.getAttribute('mode') === 'feed';
  }

  /** Opens the thread under the message `id`: a feed's post's comments. */
  #openThread(id: string): void {
    if (!this.#store.get(id)) return;
    this.#thread = id;
    this.#replyTo = null;
    this.#editing = null;
    this.#fresh();
    this.#drawBar();
    this.#drawComposer(this.#can('comment'), '');
  }

  /** Back from a thread to the list, where the message it hangs from is brought into view. */
  #shut(): void {
    if (!this.#thread) return;
    this.#reveal = this.#thread;
    this.#thread = null;
    this.#replyTo = null;
    this.#editing = null;
    this.#fresh(false);
    this.#drawBar();
    this.#drawComposer(false, '');
  }

  /** Draws the list again from nothing, as it changes what it shows. */
  #fresh(toBottom = true): void {
    this.#rowEls.clear();
    this.#ui.list.replaceChildren();
    this.#unseen = 0;
    this.#ui.pill.hidden = true;
    this.#draw(toBottom);
  }

  #drawBar(): void {
    const root = this.#thread ? this.#store.get(this.#thread) : undefined;
    this.#ui.bar.hidden = !root;
    if (!root) return;
    const who = model.shownName(root.name, root.from);
    this.#ui.barText.textContent = this.#feed() ? `Comments on ${who}’s post` : `Thread on ${who}’s message`;
  }

  #setState(s: State): void {
    this.#state = s;
    if (s !== 'broken' && s !== 'retrying') this.#problem = '';
    this.#drawTop();
    this.#drawComposer();
    this.#draw();
  }

  // ——— Drawing ———

  #me(): string {
    return this.#hub?.id ?? this.#keys?.id ?? '';
  }

  #can(perm: 'chat' | 'comment' | 'manageMessages'): boolean {
    const r = this.#roster;
    return !r || r.can(this.#me(), perm);
  }

  #shownName(id: string, fallback = ''): string {
    if (id === this.#me()) return model.shownName(this.#name(), id);
    return model.shownName(this.#people.get(id)?.name || fallback, id);
  }

  #drawTop(): void {
    const open = this.#state === 'open';
    const n = this.#people.size + (open ? 1 : 0);
    this.#ui.here.textContent = open ? `${n} here` : this.#state === 'connecting' ? 'Connecting…' : '';
    this.#ui.here.classList.toggle('on', open);
    const status = this.#ui.status;
    status.replaceChildren();
    const say = (text: string, button?: [string, () => void]) => {
      status.append(el('span', { textContent: text }));
      if (button) {
        const b = el('button', { textContent: button[0] });
        b.addEventListener('click', button[1]);
        status.append(b);
      }
    };
    switch (this.#state) {
      case 'retrying':
        say('Reconnecting…', ['Try now', () => this.#start()]);
        break;
      case 'replaced':
        say('This chat is open in another tab or window.', ['Use here', () => this.#start()]);
        break;
      case 'broken':
        say(this.#problem);
        break;
    }
    status.hidden = status.childElementCount === 0;
  }

  #atBottom(): boolean {
    const l = this.#ui.list;
    return l.scrollHeight - l.scrollTop - l.clientHeight < 48;
  }

  #toBottom(): void {
    const l = this.#ui.list;
    l.scrollTop = l.scrollHeight;
    this.#seen();
  }

  #seen(): void {
    this.#unseen = 0;
    this.#ui.pill.hidden = true;
  }

  /** Draws the messages soon: many that come at once (catching up) are drawn once. */
  #draw(toBottom = false): void {
    if (toBottom) this.#forceBottom = true;
    if (this.#drawSoon) return;
    this.#drawSoon = true;
    queueMicrotask(() => {
      this.#drawSoon = false;
      const force = this.#forceBottom;
      this.#forceBottom = false;
      this.#drawList(force);
    });
  }

  #forceBottom = false;

  #drawList(force: boolean): void {
    const list = this.#ui.list;
    const stick = force || this.#atBottom();
    const all = this.#store.list();
    const live = this.getAttribute('mode') === 'live';
    const feed = this.#feed();
    const root = this.#thread ? this.#store.get(this.#thread) : undefined;
    if (this.#thread && !root) {
      this.#thread = null;
      this.#drawBar();
      this.#drawComposer();
    }
    const threads = live ? new Map<string, model.ThreadInfo>() : model.threadsOf(all);
    const shown = root ? [root, ...all.filter((m) => m.thread === root.id)] : all.filter((m) => live || this.#inView(m));
    const from = root ? 0 : Math.max(0, shown.length - this.#shown);
    const rows = model.rows(shown.slice(from), Date.now(), feed && !root);
    const want: HTMLElement[] = [];
    if (from > 0) {
      const b = el('button', { class: 'earlier', textContent: feed ? 'Show earlier posts' : 'Show earlier messages' });
      b.dataset.act = 'earlier';
      want.push(b);
    }
    if (!rows.length && this.#state !== 'broken') {
      const nothing = feed ? 'No posts yet.' : 'No messages yet. Say hello.';
      want.push(el('div', { class: 'empty', textContent: this.#state === 'open' ? nothing : '' }));
    }
    const seen = new Set<string>();
    const v = `${this.#roster?.version ?? 0}|${this.#me()}|${live}|${feed}|${root?.id ?? ''}`;
    for (const row of rows) {
      const m = row.message;
      const quoted = m.replyTo ? this.#store.get(m.replyTo) : undefined;
      const count = threads.get(m.id)?.count ?? 0;
      const sig = `${v}|${row.head}|${row.day}|${m.text}|${m.edited}|${m.name}|${quoted?.text ?? ''}|${m.embeds.length}|${count}|${m.automod?.action ?? ''}|${m.signed}`;
      let e = this.#rowEls.get(m.id);
      if (!e || e.dataset.sig !== sig) {
        e = this.#rowEl(row, live, quoted, m === root ? null : count);
        e.dataset.sig = sig;
        this.#rowEls.set(m.id, e);
      }
      seen.add(m.id);
      want.push(e);
      if (m === root) {
        const n = shown.length - 1;
        const label = n ? model.threadLabel(n, feed) : feed ? 'No comments yet' : 'No replies yet';
        want.push(el('div', { class: 'day divider', textContent: label }));
      }
    }
    for (const id of [...this.#rowEls.keys()]) if (!seen.has(id)) this.#rowEls.delete(id);
    // Put them in order, moving only what moved, so a selection or a pointer on a message stays.
    const before = list.scrollHeight;
    const top = list.scrollTop;
    let cursor = list.firstChild;
    for (const e of want) {
      if (e === cursor) cursor = cursor.nextSibling;
      else list.insertBefore(e, cursor);
    }
    while (cursor) {
      const next = cursor.nextSibling;
      cursor.remove();
      cursor = next;
    }
    const reveal = this.#reveal ? this.#rowEls.get(this.#reveal) : undefined;
    this.#reveal = null;
    if (reveal) reveal.scrollIntoView({ block: 'center' });
    else if (stick) this.#toBottom();
    else if (this.#growUp) list.scrollTop = top + (list.scrollHeight - before);
    this.#growUp = false;
    if (this.#unseen > 0 && !stick) {
      const what = root ? 'comment' : feed ? 'post' : 'message';
      this.#ui.pill.replaceChildren(icon('down'), model.newLabel(this.#unseen, what));
      this.#ui.pill.hidden = false;
    }
  }

  #growUp = false;

  /**
   * A message's row. `count`: how many are in its thread, drawn as a way in under it; null for the message an open
   * thread hangs from.
   */
  #rowEl(row: model.Row, live: boolean, quoted: Message | undefined, count: number | null): HTMLElement {
    const m = row.message;
    const me = this.#me();
    const r = this.#roster;
    const feed = this.#feed();
    const inThread = this.#thread != null;
    const post = feed && (!inThread || count === null);
    const e = el('div', { class: `row${row.head || live ? ' head' : ''}${m.from === me ? ' mine' : ''}${post ? ' post' : ''}` });
    e.dataset.id = m.id;
    if (row.day && !live) e.append(el('div', { class: 'day', textContent: row.day }));
    const name = el('span', { class: 'name', textContent: m.name ? model.shownName(m.name, m.from) : this.#shownName(m.from) });
    const role = r?.roleOf(m.from);
    if (role?.color) name.style.color = role.color;
    const tagText = r?.isOwner(m.from) ? 'Owner' : role && role.rank >= 20 ? role.name : '';
    // Unsigned, as the app's messages still are, it is theirs only by the relay's word, and the tag says so.
    const tag = tagText ? el('span', { class: 'tag', textContent: m.signed ? tagText : `${tagText} · unverified` }) : null;
    if (tag && !m.signed) tag.title = 'Not signed by its writer: the relay says who sent it.';
    const time = el('span', { class: 'time', textContent: model.timeLabel(m.at) });
    time.title = new Date(m.at).toLocaleString();
    if (live) e.append(name, tag ?? '');
    else if (row.head) e.append(el('div', { class: 'who' }, name, tag, time));
    else e.title = new Date(m.at).toLocaleString();
    if (m.replyTo && !live) {
      const q = el('button', { class: 'quote' });
      q.dataset.act = 'jump';
      q.dataset.to = m.replyTo;
      if (quoted) q.append(el('b', { textContent: model.shownName(quoted.name, quoted.from) }), el('span', { textContent: model.snippet(model.summary(quoted)) }));
      else q.append(el('span', { textContent: 'A message no longer here' }));
      e.append(q);
    }
    const text = el('div', { class: 'text' });
    for (const p of model.linkify(live ? model.summary(m) : m.text)) {
      if (p.href) text.append(el('a', { href: p.href, target: '_blank', rel: 'noopener noreferrer nofollow ugc', textContent: p.text }));
      else text.append(p.text);
    }
    if (m.edited != null) text.append(el('span', { class: 'edited', textContent: '(edited)' }));
    // One's own the automod held as it went: others see it once a moderator lets it through.
    if (m.automod?.action === 'hold') {
      text.append(el('span', { class: 'held', textContent: 'Held for review', title: 'Others see it once a moderator lets it through.' }));
    }
    if (text.childNodes.length) e.append(text);
    if (!live) m.embeds.forEach((x, i) => e.append(this.#embedEl(m, x, i)));
    // The way into its thread: a feed's post's comments, always where one may comment; a chat message's, once it has one.
    const mayComment = this.#can('comment');
    if (!live && !inThread && count !== null && (count > 0 || (feed && mayComment))) {
      const b = el('button', { class: 'thread-link', textContent: model.threadLabel(count, feed) });
      b.prepend(icon('comment'));
      b.dataset.act = 'thread';
      b.dataset.id = m.id;
      e.append(b);
    }
    const acts = el('div', { class: 'acts' });
    const act = (what: string, label: string, ic: IconName, danger = false) => {
      const b = el('button', { class: danger ? 'danger' : '', title: label });
      b.setAttribute('aria-label', label);
      b.dataset.act = what;
      b.dataset.id = m.id;
      b.append(icon(ic));
      acts.append(b);
    };
    // A reply quotes what it answers: in the list where one may post (not a feed's, where talk goes under a post), and
    // between comments in a thread.
    if (inThread ? count !== null && mayComment : !feed && this.#can('chat')) act('reply', 'Reply', 'reply');
    if (!live && !inThread && !feed && mayComment) act('thread', 'Reply in thread', 'comment');
    if (m.from === me) act('edit', 'Edit', 'edit');
    const mayDelete = m.from === me || (r && (r.isOwner(me) || (r.can(me, 'manageMessages') && r.outranks(me, m.from))));
    if (mayDelete) act('delete', 'Delete', 'trash', true);
    if (acts.childElementCount) e.append(acts);
    return e;
  }

  #embedEl(m: Message, x: Embed, i: number): HTMLElement {
    const own = this.#renderEmbed?.(x, m, i);
    if (own) return el('div', { class: 'embed own' }, own);
    const card = el('div', { class: 'embed' });
    card.dataset.kind = x.kind;
    if (x.color) card.style.setProperty('--embed-accent', x.color);
    const opens = (b: HTMLElement, a: number | null) => {
      b.dataset.act = 'embed';
      b.dataset.id = m.id;
      b.dataset.i = String(i);
      if (a != null) b.dataset.a = String(a);
    };
    const head = el('button', { class: 'embed-head' });
    opens(head, null);
    if (x.title) head.append(el('b', { textContent: x.title }));
    const host = model.hostOf(x.link);
    if (host) head.append(el('span', { class: 'embed-host', textContent: host }));
    if (x.title || host) card.append(head);
    if (x.description) card.append(el('div', { class: 'embed-text', textContent: x.description }));
    if (x.fields.length) {
      const facts = el('dl', { class: 'embed-fields' });
      for (const f of x.fields) facts.append(el('div', {}, el('dt', { textContent: f.name }), el('dd', { textContent: f.value })));
      card.append(facts);
    }
    if (x.actions.length) {
      const row = el('div', { class: 'embed-actions' });
      x.actions.forEach((a, k) => {
        const b = el('button', { textContent: a.label });
        if (a.link) {
          // Where it goes, beside what it says: the words are the writer's, the host is the truth.
          b.title = a.link;
          b.append(el('span', { class: 'embed-host', textContent: model.hostOf(a.link) }));
        }
        opens(b, k);
        row.append(b);
      });
      card.append(row);
    }
    if (x.footer) card.append(el('div', { class: 'embed-foot', textContent: x.footer }));
    return card;
  }

  /** Says a card was clicked; opens its link where the page doesn't take it. */
  #embedClicked(id: string, i: number, a: number | null): void {
    const message = this.#store.get(id);
    const embed = message?.embeds[i];
    if (!message || !embed) return;
    const action = a == null ? null : (embed.actions[a] ?? null);
    const link = action ? action.link : embed.link;
    const detail: EmbedClick = { message, embed, index: i, action, link };
    const go = this.dispatchEvent(new CustomEvent('uplink-embed', { detail, bubbles: true, composed: true, cancelable: true }));
    if (go && link) window.open(link, '_blank', 'noopener,noreferrer');
  }

  #listClick(ev: Event): void {
    const t = ev.target as HTMLElement;
    const b = t.closest<HTMLElement>('[data-act]');
    if (!b) {
      // A tap on a message shows what can be done to it, where there is no pointer to rest on it.
      const row = t.closest<HTMLElement>('.row');
      if (t.closest('a')) return;
      for (const r of this.#ui.list.querySelectorAll('.row.picked')) if (r !== row) r.classList.remove('picked');
      row?.classList.toggle('picked');
      return;
    }
    const id = b.dataset.id ?? '';
    switch (b.dataset.act) {
      case 'earlier':
        this.#shown += PAGE;
        this.#growUp = true;
        this.#draw();
        break;
      case 'jump': {
        const to = this.#rowEls.get(b.dataset.to ?? '');
        if (to) {
          to.scrollIntoView({ block: 'center' });
          to.classList.add('flash');
          setTimeout(() => to.classList.remove('flash'), 900);
        }
        break;
      }
      case 'embed':
        this.#embedClicked(id, Number(b.dataset.i), b.dataset.a == null ? null : Number(b.dataset.a));
        break;
      case 'thread':
        this.#openThread(id);
        break;
      case 'reply':
        this.#replyTo = id;
        this.#editing = null;
        this.#drawComposer(true);
        break;
      case 'edit': {
        this.#editing = id;
        this.#replyTo = null;
        this.#drawComposer(true, this.#store.get(id)?.text ?? '');
        break;
      }
      case 'delete':
        if (!b.classList.contains('sure')) {
          b.classList.add('sure');
          b.title = 'Delete? Click again';
          setTimeout(() => b.classList.remove('sure'), 3000);
          return;
        }
        try {
          this.#chat?.delete(id);
          if (this.#store.drop(id, this.#store.get(id)?.from ?? '')) this.#dropped(id);
        } catch (err) {
          this.#fail(err);
        }
        break;
    }
  }

  #drawTyping(): void {
    clearTimeout(this.#typingTimer);
    const ids = this.#typing.who();
    this.#ui.typing.textContent = model.typingLine(ids.map((id) => this.#shownName(id)));
    if (ids.length) this.#typingTimer = setTimeout(() => this.#drawTyping(), 1000);
  }

  #fail(err: unknown): void {
    this.#error = errorText(err);
    this.dispatchEvent(new CustomEvent('uplink-error', { detail: { error: this.#error } }));
    this.#drawComposer();
  }

  /** Draws where one writes: a name first where there is none, a notice where one can't, else the box. */
  #drawComposer(focus = false, text?: string): void {
    const c = this.#ui.composer;
    const old = c.querySelector('textarea');
    const keep = text ?? old?.value ?? '';
    if (old && this.#root.activeElement === old) focus = true;
    // A name half written stays when the chat opens (or drops) under it.
    const step = c.querySelector<HTMLInputElement>('input[type=text]');
    const active = this.#root.activeElement;
    c.replaceChildren();
    const state = this.#state;
    const notice = (t: string, button?: [string, () => void]) => {
      const n = el('div', { class: 'notice', textContent: t });
      if (button) {
        const b = el('button', { textContent: button[0] });
        b.addEventListener('click', button[1]);
        n.append(b);
      }
      c.append(n);
    };
    if (state === 'broken') return void (c.hidden = true);
    c.hidden = false;
    if (state === 'banned') return notice("You can't write in this chat.");
    if (state === 'removed') return notice('You were removed from this chat.', ['Come back', () => this.#start()]);
    const inThread = this.#thread != null;
    const feed = this.#feed();
    if (state === 'open' && !this.#can(inThread ? 'comment' : 'chat')) {
      if (!inThread && this.#can('comment'))
        return notice(feed ? 'Only some people post here. Open a post’s comments to join in.' : 'You can reply in threads here, not post.');
      return notice('Only some people write here. You can read along.');
    }
    const fixedName = !!model.cleanName(this.getAttribute('name') ?? '');
    if ((!this.#name() || this.#renaming) && !fixedName) return this.#drawNameStep(step?.value, !!step && step === active);

    if (this.#replyTo || this.#editing) {
      const id = (this.#replyTo ?? this.#editing)!;
      const m = this.#store.get(id);
      const x = el('button', { class: 'x', title: 'Cancel' });
      x.setAttribute('aria-label', 'Cancel');
      x.append(icon('x'));
      x.addEventListener('click', () => this.#cancel());
      const what = this.#replyTo ? `Replying to ${m ? model.shownName(m.name, m.from) : '…'}: ${m ? model.snippet(model.summary(m), 60) : ''}` : 'Editing your message';
      c.append(el('div', { class: 'context' }, el('span', { textContent: what }), x));
    }
    const what = inThread ? (feed ? 'Write a comment' : 'Reply in thread') : feed ? 'Write a post' : 'Write a message';
    const ta = el('textarea', { rows: 1, value: keep, placeholder: state === 'open' ? what : 'Connecting…' });
    ta.setAttribute('aria-label', inThread ? (feed ? 'Comment' : 'Reply') : feed ? 'Post' : 'Message');
    ta.maxLength = 4000;
    const send = el('button', { class: 'send', textContent: this.#editing ? 'Save' : 'Send' });
    const ready = () => {
      send.disabled = state !== 'open' || !ta.value.trim();
    };
    const grow = () => {
      ta.style.height = 'auto';
      ta.style.height = `${Math.min(ta.scrollHeight + 2, 132)}px`;
    };
    ta.addEventListener('input', () => {
      ready();
      grow();
      this.#saidTyping(ta.value.trim() !== '');
    });
    ta.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        void this.#submit(ta);
      } else if (e.key === 'Escape' && (this.#replyTo || this.#editing)) {
        e.preventDefault();
        this.#cancel();
      } else if (e.key === 'Escape' && inThread && !ta.value) {
        e.preventDefault();
        this.#shut();
      } else if (e.key === 'ArrowUp' && !ta.value) {
        const all = this.#store.list();
        let mine: Message | undefined;
        for (let i = all.length - 1; i >= 0 && !mine; i--) if (all[i]!.from === this.#me() && this.#inView(all[i]!)) mine = all[i];
        if (mine) {
          e.preventDefault();
          this.#editing = mine.id;
          this.#replyTo = null;
          this.#drawComposer(true, mine.text);
        }
      }
    });
    ta.addEventListener('blur', () => this.#saidTyping(false));
    send.addEventListener('click', () => void this.#submit(ta));
    c.append(el('div', { class: 'write' }, ta, send));
    ready();
    if (!fixedName && this.#name()) {
      const change = el('button', { textContent: 'Change' });
      change.addEventListener('click', () => {
        this.#renaming = true;
        this.#drawComposer(true);
      });
      c.append(el('div', { class: 'as' }, `Writing as ${this.#name()}`, change));
    }
    if (this.#error) c.append(el('div', { class: 'err', textContent: this.#error }));
    if (focus) {
      ta.focus();
      ta.setSelectionRange(ta.value.length, ta.value.length);
    }
    if (keep) queueMicrotask(grow);
  }

  #drawNameStep(typed?: string, focus = false): void {
    const c = this.#ui.composer;
    const input = el('input', { type: 'text', value: typed ?? this.#name(), placeholder: 'Your name', maxLength: model.NAME_MOST });
    input.setAttribute('aria-label', 'Your name');
    input.setAttribute('autocomplete', 'nickname');
    const go = el('button', { class: 'send', textContent: this.#renaming ? 'Save' : 'Join' });
    const take = () => {
      const n = model.cleanName(input.value);
      if (!n) return input.focus();
      try {
        storage()?.setItem(nameStore(this.#me()), n);
      } catch {
        // kept for this visit only
      }
      this.#memoName = n;
      this.#renaming = false;
      this.#chat?.rename(n);
      this.#drawComposer(true);
    };
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        take();
      } else if (e.key === 'Escape' && this.#renaming) {
        this.#renaming = false;
        this.#drawComposer(true);
      }
    });
    go.addEventListener('click', take);
    c.append(el('div', { class: 'ask', textContent: this.#renaming ? 'Your new name in this chat' : 'Pick a name to join the chat' }));
    c.append(el('div', { class: 'write' }, input, go));
    if (focus) input.focus();
    else if (this.#renaming) queueMicrotask(() => input.focus());
  }

  #memoName = '';

  #cancel(): void {
    this.#replyTo = null;
    const wasEditing = this.#editing != null;
    this.#editing = null;
    this.#drawComposer(true, wasEditing ? '' : undefined);
  }

  #saidTyping(on: boolean): void {
    const chat = this.#chat;
    if (!chat) return;
    const now = Date.now();
    try {
      if (on && now - this.#sentTyping > TYPING_EVERY) {
        chat.typing(true);
        this.#sentTyping = now;
      } else if (!on && this.#sentTyping) {
        chat.typing(false);
        this.#sentTyping = 0;
      }
    } catch {
      // closed: nobody to tell
    }
  }

  async #submit(ta: HTMLTextAreaElement): Promise<void> {
    const text = ta.value.trim();
    const chat = this.#chat;
    if (!text || !chat || this.#state !== 'open') return;
    this.#error = '';
    try {
      if (this.#editing) {
        chat.edit(this.#editing, text);
        this.#store.edit(this.#editing, this.#hub?.id ?? '', text);
        this.#editing = null;
        this.#draw();
      } else {
        const options: { replyTo?: string; thread?: string } = {};
        if (this.#replyTo) options.replyTo = this.#replyTo;
        if (this.#thread) options.thread = this.#thread;
        const m = await chat.send(text, options);
        this.#replyTo = null;
        this.#took(m);
      }
      this.#saidTyping(false);
      this.#drawComposer(true, '');
    } catch (err) {
      this.#fail(err);
    }
  }
}

if (!customElements.get('uplink-chat')) customElements.define('uplink-chat', UplinkChat);

declare global {
  interface HTMLElementTagNameMap {
    'uplink-chat': UplinkChat;
  }
}

export { Keys };
