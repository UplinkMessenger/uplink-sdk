// JavaScript and the Rust core in one space, on a real relay. Needs both:
//   cargo build --example chat            (at the repository's root)
//   UPLINK_TEST_HUB=ws://127.0.0.1:8787/hub npm test
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { Hub, Keys, Space, SpaceChat } from '../src/index.ts';

const url = process.env.UPLINK_TEST_HUB;
const rust = fileURLToPath(new URL('../../target/debug/examples/chat', import.meta.url));

test('JavaScript and Rust hear each other, and Rust catches up on what was said before', { skip: !url || !existsSync(rust) }, async () => {
  const owner = Keys.generate();
  const space = Space.create('Interop', owner);
  const hub = await Hub.connect(url!, owner, 'js');
  const chat = await SpaceChat.open(hub, space, 'JS');
  await chat.send('said in JavaScript before Rust came');

  const fromRust = chat.next((e) => (e.type === 'message' && e.message.name === 'Rust' ? e.message.text : undefined), 20_000);
  const child = spawn(rust, [url!, space.link, 'Rust', 'said in Rust', '--for', '4']);
  let out = '';
  child.stdout.on('data', (d) => (out += d));
  assert.equal(await fromRust, 'said in Rust');
  await chat.send('said in JavaScript while Rust listens');
  await new Promise((r) => child.on('exit', r));
  const heard = out.trim().split('\n').filter(Boolean).map((l) => JSON.parse(l).text);
  assert.ok(heard.includes('said in JavaScript before Rust came'), `Rust caught up: ${heard}`);
  assert.ok(heard.includes('said in JavaScript while Rust listens'), `Rust heard: ${heard}`);
  hub.close();
});
