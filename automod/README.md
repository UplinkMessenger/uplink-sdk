# The automod

Uplink's automod decides, for each message in a space, whether it is **shown**, **held** for a moderator, or
**blocked**; and whether a person's name is fit to show. It runs on every device that reads the space, since the relay
can't read a space's messages (they are sealed end to end). Every Uplink library and the app read the same lexicon
(`lexicon.json`) the same way, step by step as below, and answer `../vectors/automod.json` alike.

It is not a language model. It reads words, after undoing the usual ways of hiding them, and weighs what it finds.
Swearing on its own is let through; slurs, hate, and urging someone to hurt themselves are blocked; threats, abuse aimed
at someone, sexual harassment and scams are held. A local model may then look over what was held (the app's on-device
Qwen, or one the SDK's dashboard talks to), but the automod stands on its own without one.

Edit `lexicon.json`, then `node automod/build.mjs` writes each language's copy (`--check` fails where one is stale).

## Levels

Each finding has a severity from 1 to 4. A space's level says what is held and what is blocked:

| level      | held at | blocked at |
|------------|---------|------------|
| `off`      | never   | never      |
| `relaxed`  | never   | 4          |
| `standard` | 3       | 4          | ← the default
| `strict`   | 2       | 3          |

The space's owner, and whoever may manage messages, are never held or blocked, and their messages are never looked at.

**By kind.** An owner may also set any of the kinds `slur`, `hate`, `threat`, `selfharm`, `harassment`, `sexual`,
`profanity` and `spam` to `allow`, `hold` or `block`, whatever the level does with it: a family circle blocks swearing,
a debate club lets insults through. A kind not set goes as the level says. `off` is still off.

## Reading a text

1. **Characters**, one code point at a time:
   - dropped where it is in a `drop` range (marks, zero-width and other invisible characters);
   - a full-width form (U+FF01–U+FF5E) becomes its ASCII one (minus 0xFEE0);
   - a character in `fold` becomes what it says there (accented Latin letters, upper or lower case, become the bare lower
     case letter; `ß` becomes `ss`);
   - then each character is lowered: A–Z (+0x20), Cyrillic U+0410–U+042F (+0x20) and U+0400–U+040F (+0x50), Greek
     U+0391–U+03A9 except U+03A2 (+0x20). Nothing else is lowered.
2. **Links**: each `http://`, `https://` or `www.` and everything after it up to an ASCII white space (space, tab,
   new line, return, form feed, vertical tab) becomes ` httplink `, and is counted.
3. **Words**: a word is a run of word characters: a–z, 0–9, the `symbols` (`@$!|+*`), and any code point from U+00C0 up
   that is not in a `breaks` range. Everything else (punctuation, the apostrophe, white space, emoji) ends a word.
4. **Each word**:
   - one starting with `@` loses its leading `@`s and is counted as a mention (nothing left: dropped);
   - one with a letter a–z in it has each character replaced by its `homoglyphs` entry, else its `leet` entry, else kept
     (so `n1gg3r` reads `nigger`, and a Cyrillic `і` among Latin letters reads `i`);
   - one with no letter a–z loses its `symbols`, and is dropped if nothing is left (`1488` and `жид` stay as they are).
5. **Letters written apart**: each run of three or more words in a row that are one letter each (a–z or from U+00C0) is
   also read as the one word they spell (`n i g g e r`). These joined words are matched as single words, never in a
   phrase.

## Matching

Letters may be repeated (`niiiigger`): a word is compared as runs of one letter. A word **fits** a term where its runs
are the term's runs, letter for letter, each at least as long as the term's (`coon` does not fit `con`; `niger` does not
fit `nigger`).

- **As a word**: the word is not in `allow`; its first runs fit the term's; and what is left of the word after them is
  empty or one of the suffixes (`suffixes`, and the term's own `sx`).
- **Inside a word** (terms with `x`): the term's runs fit somewhere among the word's, the word not in `allow`.
- **Starred** (terms of severity 3 or more): the word holds a `*`, is as long as the term, has at least two letters that
  are not `*`, and every letter is the term's or a `*` (`n*gger`).
- **A phrase** (a term with spaces): its words follow one another among the text's words (not the joined ones), each
  matching as a word with the default suffixes. A pattern word may be `a|b|c` (any of them), `{set}` (any word of that
  set in `sets`) or `*` (any word).

## Weighing

- Each term with a severity above 0 found in the text counts once: as a phrase, or else as a word, inside a word (`x`)
  or starred, among the words and the joined words.
- Each `combos` entry counts where every `all` group has a word of the text matching one of its words, and no `none`
  group does.
- `limits`: that many links or more counts as spam, 2; that many mentions, spam, 3; any word of two letters or more said
  that many times, spam, 2.
- The space's own words: each of its `hold` words found counts as `custom`, 3; each `block` word, `custom`, 4. A word
  of its own is read as a text is: one word matches as a word; several, as a phrase of exactly those words.
- **Aimed at someone**: where the text holds a mention or one of the `you` words, each `harassment` finding below 3 weighs
  one more (never more than 3; one of 4 stays 4).
- The severity is the worst finding's. What becomes of the text is the hardest of what becomes of each finding: its
  kind's own setting where the owner set one, else the level's, by that finding's severity (block beats hold beats
  allow).
- In names, a kind set to `allow` is not looked for.

## Names

A name is not fit to show where, after it is read as a text is:

- a term with `n` matches: `sub` terms of four letters or more (spaces taken out) fit somewhere inside the name's words
  run together, or inside one of its words; every other `n` term matches as a word, one of its words or all of them run
  together;
- or one of the space's `block` words (run together) fits inside it.

Where the level is `off`, or the space has names left alone, every name is fit. An unfit name is shown as `Member`
and the first four letters of the person's id.

## On the wire

The rules and the approvals are signed and kept beside the roster, as a space's description is; an older build passes
over them.

- **Rules**: `{t: "automod", a: {r: {l, b, h, n, ai, cat}, v, by, k, s}}`, kept. `l` the level, `b` and `h` the space's own
  blocked and held words (200 at most, 64 characters each), `n` whether names are looked at, `ai` what a local model
  reviewing held messages may do (`off`, `suggest`, `act`), `cat` each kind set (`{"threat": "block"}`): written only
  where one is, after `ai`, its kinds in the order above; a reader keeps only those kinds and actions. Signed over `ghost-hangout automod|` and the JSON
  `{c: <the chat room>, r, v, by, k}`, in that order, by the owner or an admin; `r` as a reader reads it back (words
  trimmed as JavaScript's `trim` does, cut to 64 code points, the first 200 kept), so sign it so. The newest version
  wins; at the same version, the signature that sorts last. Rules signed rightly by someone the roster doesn't yet
  make an admin are kept aside (each signer's newest, eight signers at most, the first heard going first) and the newest
  of them taken with the roster that trusts its signer: an admin's rules may come before the roster that makes them
  one, and one per signer so nobody's own keep them out.
- **Letting a message through**: `{t: "amok", a: {m, e, by, k, s}}`, kept: message `m` as it stood when edited at `e`
  (0: never edited). Signed over `ghost-hangout automod ok|` and `{c, m, e, by, k}`. It counts where its signer is the
  owner, or may manage messages and outranks the writer. An edit after `e` is looked at again. One is kept for each
  signer of a message (their newest), eight signers a message at most, and the message is let through where any of
  them counts; one that doesn't count for a writer who is here is not kept, so nobody stands in a moderator's way by
  approving first. (Approvals of a message not yet here can't be weighed: eight signers' can push out an earlier one,
  which comes again with the moderator's kept `amok` and their `amoks`.)
- **Catching up**: whoever answers a `sync?` hands on held messages with the rest, then the approvals of what it handed
  on (`{t: "amoks", to, a: [...]}`, a hundred at a time, each still signed by its moderator), and the rules where the
  asker's `amv` is older. A new roster looks at what is held again.
- **Sending**: what would be blocked is not sent. What would be held is sent, and its writer is shown it, marked held.
  An edit alike: into what would be blocked, refused; into what would be held, made, and marked held.
