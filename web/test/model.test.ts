import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { Message } from '../../js/src/chat.ts';
import {
  DEFAULT_HUB,
  RUN_MS,
  Store,
  TYPING_MS,
  Typing,
  backoff,
  cleanName,
  deviceLabel,
  embedSnippet,
  hubFor,
  inMain,
  linkify,
  newLabel,
  rows,
  shownName,
  snippet,
  threadLabel,
  threadsOf,
  typingLine,
  automodRefusal,
} from '../src/model.ts';

const msg = (id: string, from: string, at: number, extra: Partial<Message> = {}): Message => ({
  id,
  from,
  name: from.toUpperCase(),
  text: `text ${id}`,
  at,
  edited: null,
  replyTo: null,
  thread: null,
  raw: {},
  ...extra,
});

test('the hub: the page’s, the link’s relay, or Uplink’s own', () => {
  assert.equal(hubFor(null), DEFAULT_HUB);
  assert.equal(hubFor('relay.example.com'), 'wss://relay.example.com/hub');
  assert.equal(hubFor('relay.example.com', ' ws://127.0.0.1:8787/hub '), 'ws://127.0.0.1:8787/hub');
  assert.equal(hubFor(null, ''), DEFAULT_HUB);
});

test('a tab’s device: the site and its own mark, 64 characters at most', () => {
  assert.equal(deviceLabel('example.com', 'a1b2'), 'web example.com a1b2');
  const long = deviceLabel('x'.repeat(100), 'a1b2');
  assert.equal(long.length, 64);
  assert.ok(long.endsWith(' a1b2'));
  assert.equal(deviceLabel('', 'a1b2'), 'web page a1b2');
});

test('names', () => {
  assert.equal(cleanName('  Ada \n  Lovelace  '), 'Ada Lovelace');
  assert.equal([...cleanName('é'.repeat(60))].length, 40);
  assert.equal(cleanName('   '), '');
  assert.equal(shownName('', 'abcdef0123'), 'Guest abcd');
  assert.equal(shownName(' Ada ', 'abcdef0123'), 'Ada');
});

test('links in text: http and https, without the sentence’s punctuation', () => {
  assert.deepEqual(linkify('see https://example.com/a?b=1.'), [
    { text: 'see ' },
    { text: 'https://example.com/a?b=1', href: 'https://example.com/a?b=1' },
    { text: '.' },
  ]);
  assert.deepEqual(linkify('(at http://x.io/wiki/A_(b))'), [
    { text: '(at ' },
    { text: 'http://x.io/wiki/A_(b)', href: 'http://x.io/wiki/A_(b)' },
    { text: ')' },
  ]);
  assert.deepEqual(linkify('javascript:alert(1) and ftp://x'), [{ text: 'javascript:alert(1) and ftp://x' }]);
  assert.deepEqual(linkify('no links'), [{ text: 'no links' }]);
  assert.deepEqual(linkify('https://'), [{ text: 'https://' }]);
  assert.deepEqual(linkify('a https://a.b, https://c.d!'), [
    { text: 'a ' },
    { text: 'https://a.b', href: 'https://a.b' },
    { text: ', ' },
    { text: 'https://c.d', href: 'https://c.d' },
    { text: '!' },
  ]);
  assert.deepEqual(linkify('<https://a.b>'), [{ text: '<' }, { text: 'https://a.b', href: 'https://a.b' }, { text: '>' }]);
});

test('a snippet: one line, cut with an ellipsis', () => {
  assert.equal(snippet('a\n  b'), 'a b');
  assert.equal(snippet('abcdefghij', 5), 'abcd…');
  assert.equal(snippet('abcde', 5), 'abcde');
});

test('rows: runs by one writer, broken by time, a reply, a name or a day', () => {
  const day = new Date(2026, 11, 10, 12, 0).getTime();
  const ms = [
    msg('1', 'a', day),
    msg('2', 'a', day + 1000),
    msg('3', 'b', day + 2000),
    msg('4', 'b', day + 2000 + RUN_MS + 1),
    msg('5', 'b', day + 2000 + RUN_MS + 2, { replyTo: '1' }),
    msg('6', 'b', day + 2000 + RUN_MS + 3, { name: 'Other' }),
    msg('7', 'b', day + 86_400_000),
  ];
  const r = rows(ms, day + 86_400_000 + 5);
  assert.deepEqual(
    r.map((x) => x.head),
    [true, false, true, true, true, true, true],
  );
  assert.equal(r[0]!.day, 'Yesterday');
  assert.equal(r[1]!.day, null);
  assert.equal(r[6]!.day, 'Today');
});

test('typing: on, off, and gone quiet', () => {
  const t = new Typing();
  t.set('a', true, 0);
  t.set('b', true, 10);
  assert.deepEqual(t.who(20), ['a', 'b']);
  t.set('a', false, 30);
  assert.deepEqual(t.who(40), ['b']);
  assert.deepEqual(t.who(10 + TYPING_MS), []);
  assert.equal(typingLine([]), '');
  assert.equal(typingLine(['Ada']), 'Ada is typing…');
  assert.equal(typingLine(['Ada', 'Bo']), 'Ada and Bo are typing…');
  assert.equal(typingLine(['Ada', 'Bo', 'Cy']), '3 people are typing…');
});

test('the store: by id, in order, edits, deletions, and the oldest let go', () => {
  const s = new Store(3);
  assert.ok(s.add(msg('b', 'x', 20)));
  assert.ok(s.add(msg('a', 'x', 10)));
  assert.ok(!s.add(msg('a', 'x', 10)), 'held already');
  assert.ok(s.add(msg('c', 'x', 20)));
  assert.deepEqual(
    s.list().map((m) => m.id),
    ['a', 'b', 'c'],
  );
  assert.ok(s.edit('b', 'x', 'new', 99));
  assert.equal(s.get('b')!.text, 'new');
  assert.equal(s.get('b')!.edited, 99);
  assert.ok(!s.edit('zz', 'x', 'x'));
  // Another's message under its id changes nothing of it.
  assert.ok(!s.edit('b', 'other', 'theirs') && !s.drop('b', 'other'));
  assert.equal(s.get('b')!.text, 'new');
  assert.ok(s.add(msg('d', 'x', 30)));
  assert.deepEqual(
    s.list().map((m) => m.id),
    ['b', 'c', 'd'],
    'a let go',
  );
  assert.ok(s.drop('c', 'x'));
  assert.ok(!s.drop('c', 'x'));
  assert.deepEqual(
    s.list().map((m) => m.id),
    ['b', 'd'],
  );
});

test('backoff: 1 s doubling to 30 s, spread', () => {
  assert.equal(backoff(0, 0.5), 1000);
  assert.equal(backoff(1, 0.5), 2000);
  assert.equal(backoff(10, 0.5), 30_000);
  assert.equal(backoff(0, 0), 800);
  assert.equal(backoff(0, 1), 1200);
});

test('the embed snippet', () => {
  assert.equal(
    embedSnippet({ script: 'https://satellite.im/sdk/uplink-chat.js', link: 'https://satellite.im/join/#ab"c' }),
    '<script src="https://satellite.im/sdk/uplink-chat.js" defer></script>\n<uplink-chat space="https://satellite.im/join/#ab&quot;c"></uplink-chat>',
  );
  assert.equal(
    embedSnippet({ script: 's.js', link: 'L', mode: 'live', theme: 'light', height: '480px' }),
    '<script src="s.js" defer></script>\n<uplink-chat space="L" mode="live" theme="light" style="height: 480px"></uplink-chat>',
  );
  assert.match(embedSnippet({ script: 's-1.js', integrity: 'sha384-AB+/=', link: 'L' }), /^<script src="s-1\.js" integrity="sha384-AB\+\/=" crossorigin="anonymous" defer><\/script>/);
});

test('a feed: every post its own row, with its writer', () => {
  const t = Date.UTC(2026, 11, 10, 12);
  const r = rows([msg('a', 'x', t), msg('b', 'x', t + 1000)], t, true);
  assert.deepEqual(r.map((x) => x.head), [true, true]);
  assert.deepEqual(rows([msg('a', 'x', t), msg('b', 'x', t + 1000)], t).map((x) => x.head), [true, false]);
});

test('threads: counted under the message they hang from, and kept out of the main list while it is held', () => {
  const t = Date.UTC(2026, 11, 10, 12);
  const post = msg('p', 'leader', t);
  const c1 = msg('c1', 'a', t + 1, { thread: 'p' });
  const c2 = msg('c2', 'b', t + 2, { thread: 'p' });
  const lost = msg('c3', 'b', t + 3, { thread: 'gone' });
  const all = [post, c1, c2, lost];
  const threads = threadsOf(all);
  assert.equal(threads.get('p')?.count, 2);
  assert.equal(threads.get('p')?.last.id, 'c2');
  const held = (id: string) => all.some((m) => m.id === id);
  assert.deepEqual(all.filter((m) => inMain(m, held)).map((m) => m.id), ['p', 'c3']);
  assert.deepEqual(all.filter((m) => inMain(m, held, true)).map((m) => m.id), ['p'], 'a feed draws posts alone');
  assert.equal(threadLabel(0, true), 'Comment');
  assert.equal(threadLabel(1, true), '1 comment');
  assert.equal(threadLabel(3, true), '3 comments');
  assert.equal(threadLabel(1, false), '1 reply');
  assert.equal(threadLabel(2, false), '2 replies');
  assert.equal(newLabel(1, 'post'), '1 new post');
  assert.equal(newLabel(4, 'comment'), '4 new comments');
});

test('a send the automod blocks is said plainly; anything else is left as it is', () => {
  assert.equal(automodRefusal('blocked by the automod: slur'), "Not sent: this space's automod blocks a slur. Change it and send again.");
  assert.equal(automodRefusal('blocked by the automod: custom'), "Not sent: this space's automod blocks a word this space blocks. Change it and send again.");
  assert.equal(automodRefusal('not connected yet'), null);
});

test('one\'s own message, held as it went, is no longer marked once let through', () => {
  const s = new Store();
  const verdict = { action: 'hold' as const, severity: 3, reasons: [{ category: 'harassment' as const, severity: 3, match: 'b***h' }] };
  s.add(msg('a', 'me', 1, { automod: verdict }));
  assert.equal(s.get('a')?.automod?.action, 'hold');
  assert.equal(s.released('a'), true);
  assert.equal(s.get('a')?.automod, undefined);
  assert.equal(s.released('a'), false, 'nothing left to clear');
  assert.equal(s.released('nope'), false);
});
