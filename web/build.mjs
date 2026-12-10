// Builds the drop-in chat and the owner's dashboard into dist/: `node build.mjs` (`--watch` to keep at it).
//   dist/uplink-chat.js   one file for a <script> tag: defines <uplink-chat>
//   dist/uplink-chat.mjs  the same as a module, for a bundler (import '@satellite-im/uplink-chat')
//   dist/admin/           the dashboard: index.html and admin.js, static, to host anywhere
import { build, context } from 'esbuild';
import { copyFile, mkdir } from 'node:fs/promises';

const watch = process.argv.includes('--watch');
const common = { bundle: true, minify: !watch, sourcemap: watch ? 'inline' : false, target: ['es2020', 'safari15'], legalComments: 'eof', logLevel: 'info',
  banner: { js: '/* Uplink: https://github.com/UplinkMessenger/uplink-sdk (web/), AGPL-3.0-only. */' } };
const jobs = [
  { ...common, entryPoints: ['src/element.ts'], outfile: 'dist/uplink-chat.js', format: 'iife', globalName: 'UplinkChat' },
  { ...common, entryPoints: ['src/element.ts'], outfile: 'dist/uplink-chat.mjs', format: 'esm' },
  { ...common, entryPoints: ['src/admin.ts'], outfile: 'dist/admin/admin.js', format: 'iife' },
];

await mkdir('dist/admin', { recursive: true });
await copyFile('admin/index.html', 'dist/admin/index.html');
if (watch) for (const j of jobs) await (await context(j)).watch();
else await Promise.all(jobs.map((j) => build(j)));
