// Writes each language's copy of the automod's lexicon (automod/README.md) from automod/lexicon.json, with the table
// of accented letters worked out here once (from Unicode's decompositions), so every library folds them alike.
//
//   node automod/build.mjs           write them
//   node automod/build.mjs --check   fail where one is not what it would write
import { readFileSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..');
const source = JSON.parse(readFileSync(join(ROOT, 'automod/lexicon.json'), 'utf8'));

// Latin letters with marks, upper and lower case, as the bare lower-case letter (é, É, ŝ, ḱ → e, e, s, k); and the few
// letters that are not a letter with a mark but read as one or two Latin letters.
const fold = {};
for (const [from, to] of [[0xc0, 0x24f], [0x1e00, 0x1eff]]) {
  for (let cp = from; cp <= to; cp++) {
    const ch = String.fromCodePoint(cp);
    const d = ch.normalize('NFD');
    if (d.length > 1 && /^[A-Za-z]$/.test(d[0])) fold[ch] = d[0].toLowerCase();
  }
}
Object.assign(fold, { ß: 'ss', ẞ: 'ss', æ: 'ae', Æ: 'ae', ø: 'o', Ø: 'o', œ: 'oe', Œ: 'oe', ł: 'l', Ł: 'l', đ: 'd', Đ: 'd', ð: 'd', Ð: 'd', þ: 'th', Þ: 'th', ı: 'i', ħ: 'h', Ħ: 'h', ŧ: 't', Ŧ: 't', ŋ: 'n', Ŋ: 'n' });

const { about, ...rest } = source;
const lexicon = { ...rest, fold };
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
