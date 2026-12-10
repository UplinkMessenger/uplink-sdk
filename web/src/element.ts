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
 * `light`), `mode` (`chat`, or `live` for one line a message, as beside a stream), `header` (`off` to leave out the
 * top). Each visitor gets a key of their own, kept in this site's storage, so a ban holds on them and their messages
 * stay theirs to edit; a page that knows its users can hand one in through the `keys` property instead.
 *
 * Events: `uplink-ready` (`detail: { id, space }`), `uplink-message` (`detail: { message }`), `uplink-error`
 * (`detail: { error }`).
 */
import type { ChatEvent, Message, Person } from '../../js/src/chat.ts';
import { SpaceChat } from '../../js/src/chat.ts';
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
  return err instanceof Error ? err.message : String(err);
}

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
  readonly #typing = new model.Typing();
  #people = new Map<string, Person>();
  #shown = PAGE;
  #replyTo: string | null = null;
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
    this.#ui = { title, here, open, status, list, typing, pill, composer };
    this.#root.append(
      style,
      el(
        'div',
        { class: 'frame' },
        el('header', {}, el('div', { class: 'title' }, title, here), open),
        status,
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

  /** The key this visitor writes as: one kept in this site's storage unless the page hands one in. */
  get keys(): Keys | null {
    return this.#keys;
  }

  set keys(k: Keys | string | null) {
    const keys = typeof k === 'string' ? Keys.fromHex(k.trim()) : k;
    if (keys?.id === this.#keys?.id) return;
    this.#keys = keys;
    if (this.isConnected) this.#start();
  }

  /** Writes `text` as this visitor. */
  async send(text: string, options: { replyTo?: string } = {}): Promise<Message> {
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
      this.#rowEls.clear();
      this.#ui.list.replaceChildren();
      this.#draw(true);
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

  #keepRoster(space: Space, r: Roster): void {
    try {
      if (r.sig) storage()?.setItem(rosterStore(space.chatRoom), JSON.stringify(r));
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
      this.#store.list().map((m) => m.id).forEach((id) => this.#store.drop(id));
      this.#rowEls.clear();
      this.#ui.list.replaceChildren();
      this.#roster = null;
      this.#shown = PAGE;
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
      const chat = await SpaceChat.open(hub, space, this.#name(), { roster: this.#roster });
      if (gen !== this.#gen) {
        chat.close();
        hub.close();
        return;
      }
      this.#chat = chat;
      this.#roster = chat.roster;
      this.#tries = 0;
      chat.on((e) => this.#heard(e, gen));
      for (const m of chat.messages) this.#store.add(m);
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
        if (this.#store.edit(e.id, e.text)) this.#draw();
        break;
      case 'deleted':
        if (this.#store.drop(e.id)) {
          if (this.#replyTo === e.id) this.#replyTo = null;
          if (this.#editing === e.id) this.#editing = null;
          this.#draw();
          this.#drawComposer();
        }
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
    if (!mine && !this.#atBottom()) this.#unseen++;
    this.#draw(mine);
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

  #can(perm: 'chat' | 'manageMessages'): boolean {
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
    const from = Math.max(0, all.length - this.#shown);
    const rows = model.rows(all.slice(from));
    const want: HTMLElement[] = [];
    if (from > 0) {
      const b = el('button', { class: 'earlier', textContent: 'Show earlier messages' });
      b.dataset.act = 'earlier';
      want.push(b);
    }
    if (!rows.length && this.#state !== 'broken') {
      want.push(el('div', { class: 'empty', textContent: this.#state === 'open' ? 'No messages yet. Say hello.' : '' }));
    }
    const seen = new Set<string>();
    const v = `${this.#roster?.version ?? 0}|${this.#me()}|${live}`;
    for (const row of rows) {
      const m = row.message;
      const quoted = m.replyTo ? this.#store.get(m.replyTo) : undefined;
      const sig = `${v}|${row.head}|${row.day}|${m.text}|${m.edited}|${m.name}|${quoted?.text ?? ''}`;
      let e = this.#rowEls.get(m.id);
      if (!e || e.dataset.sig !== sig) {
        e = this.#rowEl(row, live, quoted);
        e.dataset.sig = sig;
        this.#rowEls.set(m.id, e);
      }
      seen.add(m.id);
      want.push(e);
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
    if (stick) this.#toBottom();
    else if (this.#growUp) list.scrollTop = top + (list.scrollHeight - before);
    this.#growUp = false;
    if (this.#unseen > 0 && !stick) {
      this.#ui.pill.replaceChildren(icon('down'), `${this.#unseen} new message${this.#unseen === 1 ? '' : 's'}`);
      this.#ui.pill.hidden = false;
    }
  }

  #growUp = false;

  #rowEl(row: model.Row, live: boolean, quoted: Message | undefined): HTMLElement {
    const m = row.message;
    const me = this.#me();
    const r = this.#roster;
    const e = el('div', { class: `row${row.head || live ? ' head' : ''}${m.from === me ? ' mine' : ''}` });
    e.dataset.id = m.id;
    if (row.day && !live) e.append(el('div', { class: 'day', textContent: row.day }));
    const name = el('span', { class: 'name', textContent: m.name ? model.shownName(m.name, m.from) : this.#shownName(m.from) });
    const role = r?.roleOf(m.from);
    if (role?.color) name.style.color = role.color;
    const tagText = r?.isOwner(m.from) ? 'Owner' : role && role.rank >= 20 ? role.name : '';
    const tag = tagText ? el('span', { class: 'tag', textContent: tagText }) : null;
    const time = el('span', { class: 'time', textContent: model.timeLabel(m.at) });
    time.title = new Date(m.at).toLocaleString();
    if (live) e.append(name, tag ?? '');
    else if (row.head) e.append(el('div', { class: 'who' }, name, tag, time));
    else e.title = new Date(m.at).toLocaleString();
    if (m.replyTo && !live) {
      const q = el('button', { class: 'quote' });
      q.dataset.act = 'jump';
      q.dataset.to = m.replyTo;
      if (quoted) q.append(el('b', { textContent: model.shownName(quoted.name, quoted.from) }), el('span', { textContent: model.snippet(quoted.text) }));
      else q.append(el('span', { textContent: 'A message no longer here' }));
      e.append(q);
    }
    const text = el('div', { class: 'text' });
    for (const p of model.linkify(m.text)) {
      if (p.href) text.append(el('a', { href: p.href, target: '_blank', rel: 'noopener noreferrer nofollow ugc', textContent: p.text }));
      else text.append(p.text);
    }
    if (m.edited != null) text.append(el('span', { class: 'edited', textContent: '(edited)' }));
    e.append(text);
    const acts = el('div', { class: 'acts' });
    const act = (what: string, label: string, ic: IconName, danger = false) => {
      const b = el('button', { class: danger ? 'danger' : '', title: label });
      b.setAttribute('aria-label', label);
      b.dataset.act = what;
      b.dataset.id = m.id;
      b.append(icon(ic));
      acts.append(b);
    };
    if (this.#can('chat')) act('reply', 'Reply', 'reply');
    if (m.from === me) act('edit', 'Edit', 'edit');
    const mayDelete = m.from === me || (r && (r.isOwner(me) || (r.can(me, 'manageMessages') && r.outranks(me, m.from))));
    if (mayDelete) act('delete', 'Delete', 'trash', true);
    if (acts.childElementCount) e.append(acts);
    return e;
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
          if (this.#store.drop(id)) this.#draw();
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
    if (state === 'open' && !this.#can('chat')) return notice('Only some people write here. You can read along.');
    const fixedName = !!model.cleanName(this.getAttribute('name') ?? '');
    if ((!this.#name() || this.#renaming) && !fixedName) return this.#drawNameStep();

    if (this.#replyTo || this.#editing) {
      const id = (this.#replyTo ?? this.#editing)!;
      const m = this.#store.get(id);
      const x = el('button', { class: 'x', title: 'Cancel' });
      x.setAttribute('aria-label', 'Cancel');
      x.append(icon('x'));
      x.addEventListener('click', () => this.#cancel());
      const what = this.#replyTo ? `Replying to ${m ? model.shownName(m.name, m.from) : '…'}: ${m ? model.snippet(m.text, 60) : ''}` : 'Editing your message';
      c.append(el('div', { class: 'context' }, el('span', { textContent: what }), x));
    }
    const ta = el('textarea', { rows: 1, value: keep, placeholder: state === 'open' ? 'Write a message' : 'Connecting…' });
    ta.setAttribute('aria-label', 'Message');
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
      } else if (e.key === 'ArrowUp' && !ta.value) {
        const all = this.#store.list();
        let mine: Message | undefined;
        for (let i = all.length - 1; i >= 0 && !mine; i--) if (all[i]!.from === this.#me()) mine = all[i];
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

  #drawNameStep(): void {
    const c = this.#ui.composer;
    const input = el('input', { type: 'text', value: this.#name(), placeholder: 'Your name', maxLength: model.NAME_MOST });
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
    if (this.#renaming) queueMicrotask(() => input.focus());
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
        this.#store.edit(this.#editing, text);
        this.#editing = null;
        this.#draw();
      } else {
        const m = await chat.send(text, this.#replyTo ? { replyTo: this.#replyTo } : {});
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
