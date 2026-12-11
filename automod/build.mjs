// Writes each language's copy of the automod's lexicon (automod/README.md) from automod/lexicon.json, with what it
// takes from Unicode (characters folded, dropped, and between words) worked out here once, so every library reads alike.
//
//   node automod/build.mjs           write them
//   node automod/build.mjs --check   fail where one is not what it would write
import { readFileSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..');
const source = JSON.parse(readFileSync(join(ROOT, 'automod/lexicon.json'), 'utf8'));

// Unicode, worked out here once so every library reads alike whatever Unicode its language knows. Ranges are
// [first, last] code points, in order.
function ranges(test) {
  const out = [];
  let start = -1;
  for (let cp = 0; cp <= 0x110000; cp++) {
    const yes = cp <= 0x10ffff && !(cp >= 0xd800 && cp <= 0xdfff) && test(String.fromCodePoint(cp), cp);
    if (yes && start < 0) start = cp;
    if (!yes && start >= 0) {
      out.push([start, cp - 1]);
      start = -1;
    }
  }
  return out;
}
const HANGUL_AND_HAN = [[0x2e80, 0x2fdf], [0x3000, 0x9fff], [0xac00, 0xd7af], [0xf900, 0xfaff], [0x20000, 0x3ffff]];

// Not read at all: marks (accents, Zalgo), format characters and what Unicode says may be left unshown.
const drop = ranges((c) => /^[\p{M}\p{Cf}\p{Default_Ignorable_Code_Point}]$/u.test(c));
// Between words: punctuation, symbols (emoji among them) and spaces past Latin-1's first half.
const breaks = ranges((c, cp) => cp >= 0xc0 && /^[\p{P}\p{S}\p{Z}\p{Cc}\p{Co}]$/u.test(c) && !source.hiders.includes(c));

// Each character Unicode writes another way (é, ﬁ, ｆ, 𝐟, ⓕ, ⒡, ſ, ¹ → e, fi, f, f, f, f, s, 1): that way, its marks
// and brackets gone, Latin letters in lower case; other letters keep their case, for the look-alikes are told by it.
const fold = {};
const plain = (s) => s.normalize('NFKD').replace(/[\p{M}()]/gu, '');
for (let cp = 0xa0; cp <= 0x10ffff; cp++) {
  if ((cp >= 0xd800 && cp <= 0xdfff) || HANGUL_AND_HAN.some(([a, b]) => cp >= a && cp <= b)) continue;
  const ch = String.fromCodePoint(cp);
  const d = plain(ch);
  if (d === ch || d.length === 0) continue;
  const cps = [...d];
  if (/^[A-Za-z0-9]{1,4}$/.test(d)) fold[ch] = d.toLowerCase();
  else if (cps.length === 1 && /^[\x21-\x7e]$/.test(d)) fold[ch] = d;
  else if (cps.length <= 4 && cps.every((c) => /^[\p{L}\p{N}]$/u.test(c))) fold[ch] = d.replace(/[A-Z]/g, (c) => c.toLowerCase());
}
// Letters Unicode doesn't write another way but that read as Latin ones (ø, ł, ᴀ, 🅐, 🇦, ...): the lexicon's own.
Object.assign(fold, { ß: 'ss', ẞ: 'ss', æ: 'ae', Æ: 'ae', œ: 'oe', Œ: 'oe', ð: 'd', Ð: 'd', þ: 'th', Þ: 'th', ŋ: 'n', Ŋ: 'n' });
for (const [ch, to] of Object.entries(source.letters)) if (!(ch in fold)) fold[ch] = to;

// The lexicon's own words as a message's are read: marks off, the same characters folded, so they meet.
const dropped = (cp) => drop.some(([a, b]) => cp >= a && cp <= b);
const asRead = (s) => {
  let out = '';
  for (const ch of s) {
    if (dropped(ch.codePointAt(0))) continue;
    out += fold[ch] ?? ch;
  }
  return out;
};
const words = (list) => list.map(asRead);
const { about, letters, ...rest } = source;
const lexicon = {
  ...rest,
  allow: words(rest.allow),
  allowPhrases: words(rest.allowPhrases),
  negations: words(rest.negations),
  you: words(rest.you),
  sets: Object.fromEntries(Object.entries(rest.sets).map(([k, v]) => [k, words(v)])),
  terms: rest.terms.map((t) => ({ ...t, t: asRead(t.t), ...(t.sx ? { sx: words(t.sx) } : {}) })),
  combos: rest.combos.map((c) => ({ ...c, all: c.all.map(words), ...(c.none ? { none: c.none.map(words) } : {}) })),
  fold,
  drop,
  breaks,
};
const json = JSON.stringify(lexicon);
const head = 'Written by automod/build.mjs from automod/lexicon.json: edit that, not this.';

const outputs = {
  'js/src/automod_lexicon.ts': `// ${head}\n/* eslint-disable */\nexport const LEXICON = ${json} as const;\n`,
  'go/automod_lexicon.json': json + '\n',
  'core/src/automod_lexicon.json': json + '\n',
  'dart/lib/src/automod_lexicon.dart': `// ${head}\n// ignore_for_file: prefer_single_quotes, lines_longer_than_80_chars\n\n/// The automod's lexicon, as JSON.\nconst automodLexicon = r'''${json}''';\n`,
};
if (json.includes("'''")) throw new Error("the lexicon can't hold ''' (the Dart copy is a raw string)");

const check = process.argv.includes('--check');
let wrong = 0;
for (const [path, text] of Object.entries(outputs)) {
  const at = join(ROOT, path);
  if (check) {
    if (!existsSync(at) || readFileSync(at, 'utf8') !== text) {
      console.error(`x ${path} is not what automod/build.mjs writes: run it`);
      wrong++;
    }
  } else {
    writeFileSync(at, text);
    console.log(`ok ${path}`);
  }
}
if (wrong) process.exit(1);
