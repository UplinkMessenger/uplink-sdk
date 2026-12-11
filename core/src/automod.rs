//! Uplink's automod: whether a message is fine, held for review, or blocked, and whether a name is one to show, worked
//! out the same way on every device and in every Uplink library from the lexicon in `automod/lexicon.json`
//! (`automod/README.md` says how, step by step; `vectors/automod.json` holds every library to it). It is no language
//! model: it reads words, after undoing the usual ways of hiding them (look-alike letters, accents, digits for letters,
//! letters spaced out, letters repeated), and weighs what it finds. Swearing on its own is let through; slurs and hate
//! are blocked; threats, targeted abuse and scams are held for a moderator, who may then let them through.
//!
//! Everything here counts in Unicode code points (`chars()`), never bytes, as the other libraries do.
//!
//! The two signed pieces, kept beside the roster as a space's description is (never in it, since an older build
//! rebuilds a roster's signed bytes from the fields it knows):
//!
//! - [SpaceAutomod]: the space's rules, numbered, signed by its owner or an admin.
//! - [AutomodApproval]: a moderator letting one held message through, signed, so anyone catching a newcomer up can pass
//!   it on (the hub keeps only a room's newest packets).

use std::collections::{BTreeMap, HashMap, HashSet};
use std::sync::OnceLock;

use serde::Deserialize;
use serde_json::{json, Map, Value};

use crate::crypto::{self, Keys};
use crate::roster::{Perm, Roster};

/// How hard the automod looks: off, only the worst blocked, the default, or more held and blocked.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Default)]
pub enum AutomodLevel {
    Off,
    Relaxed,
    #[default]
    Standard,
    Strict,
}

impl AutomodLevel {
    pub const ALL: [AutomodLevel; 4] = [
        AutomodLevel::Off,
        AutomodLevel::Relaxed,
        AutomodLevel::Standard,
        AutomodLevel::Strict,
    ];

    /// Its word on the wire.
    pub fn wire(self) -> &'static str {
        match self {
            AutomodLevel::Off => "off",
            AutomodLevel::Relaxed => "relaxed",
            AutomodLevel::Standard => "standard",
            AutomodLevel::Strict => "strict",
        }
    }

    pub fn named(s: &str) -> Option<AutomodLevel> {
        AutomodLevel::ALL.into_iter().find(|l| l.wire() == s)
    }
}

/// What becomes of a message: shown, held for a moderator, or not shown at all. Ordered by how hard: block beats hold
/// beats allow.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub enum AutomodAction {
    Allow,
    Hold,
    Block,
}

impl AutomodAction {
    pub const ALL: [AutomodAction; 3] = [
        AutomodAction::Allow,
        AutomodAction::Hold,
        AutomodAction::Block,
    ];

    pub fn wire(self) -> &'static str {
        match self {
            AutomodAction::Allow => "allow",
            AutomodAction::Hold => "hold",
            AutomodAction::Block => "block",
        }
    }

    pub fn named(s: &str) -> Option<AutomodAction> {
        AutomodAction::ALL.into_iter().find(|a| a.wire() == s)
    }
}

/// What a local model reviewing held messages may do: nothing, say what it thinks, or let through and take away.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Default)]
pub enum AutomodAi {
    Off,
    #[default]
    Suggest,
    Act,
}

impl AutomodAi {
    pub const ALL: [AutomodAi; 3] = [AutomodAi::Off, AutomodAi::Suggest, AutomodAi::Act];

    pub fn wire(self) -> &'static str {
        match self {
            AutomodAi::Off => "off",
            AutomodAi::Suggest => "suggest",
            AutomodAi::Act => "act",
        }
    }

    pub fn named(s: &str) -> Option<AutomodAi> {
        AutomodAi::ALL.into_iter().find(|a| a.wire() == s)
    }
}

/// A space's own lists hold this many words each, of up to this many characters.
pub const WORDS_MOST: usize = 200;
pub const WORD_LENGTH: usize = 64;

/// The kinds an owner may set one by one ([AutomodRules::kinds]), in their order on the wire; a space's own words are
/// set by its own lists.
pub const KINDS: [&str; 8] = [
    "slur",
    "hate",
    "threat",
    "selfharm",
    "harassment",
    "sexual",
    "profanity",
    "spam",
];

/// A space's automod as its owner or an admin set it. On unless an owner says otherwise ([AutomodRules::default]):
/// the standard level, names looked at, a local model only suggesting.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct AutomodRules {
    pub level: AutomodLevel,
    /// Words or phrases of the space's own that are blocked.
    pub block: Vec<String>,
    /// Words or phrases of the space's own that are held.
    pub hold: Vec<String>,
    /// Whether names are looked at too: one that isn't fit is shown as "Member" and a few letters of the id.
    pub names: bool,
    pub ai: AutomodAi,
    /// What becomes of each kind of message ([KINDS]) where the owner chose otherwise than the level does.
    pub kinds: BTreeMap<String, AutomodAction>,
}

impl AutomodRules {
    /// The default's: standard, no words of the space's own, names looked at, a local model only suggesting.
    pub const DEFAULT: AutomodRules = AutomodRules {
        level: AutomodLevel::Standard,
        block: Vec::new(),
        hold: Vec::new(),
        names: true,
        ai: AutomodAi::Suggest,
        kinds: BTreeMap::new(),
    };

    /// On the wire: `{l, b, h, n, ai}`, in that order, then `cat` (each kind set, in [KINDS]' order) where any is.
    pub fn to_json(&self) -> Value {
        let mut j = json!({
            "l": self.level.wire(),
            "b": self.block,
            "h": self.hold,
            "n": self.names,
            "ai": self.ai.wire(),
        });
        let cat: Map<String, Value> = KINDS
            .iter()
            .filter_map(|k| self.kinds.get(*k).map(|a| (k.to_string(), a.wire().into())))
            .collect();
        if !cat.is_empty() {
            j["cat"] = Value::Object(cat);
        }
        j
    }

    /// These rules with `kind` ([KINDS]) set to `action`, or back to the level's way where `action` is `None`.
    pub fn with_kind(mut self, kind: &str, action: Option<AutomodAction>) -> AutomodRules {
        match action {
            Some(a) if KINDS.contains(&kind) => {
                self.kinds.insert(kind.into(), a);
            }
            Some(_) => {}
            None => {
                self.kinds.remove(kind);
            }
        }
        self
    }

    /// From the wire; what is missing or not understood is the default's. The space's own words are trimmed, empty
    /// ones left out, each cut to [WORD_LENGTH] characters, and only the first [WORDS_MOST] kept. Of `cat`, only the
    /// kinds in [KINDS] set to an action are kept.
    pub fn from_json(j: &Value) -> AutomodRules {
        let empty = Map::new();
        let o = j.as_object().unwrap_or(&empty);
        let words = |v: Option<&Value>| -> Vec<String> {
            v.and_then(Value::as_array)
                .map(|a| {
                    a.iter()
                        .filter_map(Value::as_str)
                        .filter(|w| !js_trim(w).is_empty())
                        .map(|w| js_trim(w).chars().take(WORD_LENGTH).collect())
                        .take(WORDS_MOST)
                        .collect()
                })
                .unwrap_or_default()
        };
        AutomodRules {
            level: o
                .get("l")
                .and_then(Value::as_str)
                .and_then(AutomodLevel::named)
                .unwrap_or(AutomodRules::DEFAULT.level),
            block: words(o.get("b")),
            hold: words(o.get("h")),
            names: o
                .get("n")
                .and_then(Value::as_bool)
                .unwrap_or(AutomodRules::DEFAULT.names),
            ai: o
                .get("ai")
                .and_then(Value::as_str)
                .and_then(AutomodAi::named)
                .unwrap_or(AutomodRules::DEFAULT.ai),
            kinds: o
                .get("cat")
                .and_then(Value::as_object)
                .map(|cat| {
                    KINDS
                        .iter()
                        .filter_map(|k| {
                            let a = cat.get(*k)?.as_str().and_then(AutomodAction::named)?;
                            Some((k.to_string(), a))
                        })
                        .collect()
                })
                .unwrap_or_default(),
        }
    }
}

impl Default for AutomodRules {
    fn default() -> Self {
        AutomodRules::DEFAULT
    }
}

/// The default rules, to lend where a space has none of its own yet.
pub(crate) static DEFAULT_RULES: AutomodRules = AutomodRules::DEFAULT;

/// One thing found.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct AutomodReason {
    /// `slur`, `hate`, `threat`, `selfharm`, `harassment`, `sexual`, `profanity`, `spam` or `custom` (the lexicon's).
    pub category: String,
    /// 1 to 4.
    pub severity: u8,
    /// The word found with its middle letters hidden (`n****r`), or the phrase as written.
    pub matched: String,
}

/// What becomes of a text.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Verdict {
    pub action: AutomodAction,
    /// 0 to 4: the worst found.
    pub severity: u8,
    /// The worst first.
    pub reasons: Vec<AutomodReason>,
}

/// Whether a name is one to show, and if not, why.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct NameVerdict {
    pub ok: bool,
    pub category: Option<String>,
    pub matched: Option<String>,
}

// --- the lexicon -------------------------------------------------------------------------------------------------

#[derive(Deserialize)]
struct Cut {
    hold: i64,
    block: i64,
}

#[derive(Deserialize)]
struct Limits {
    links: usize,
    mentions: usize,
    repeat: usize,
}

#[derive(Deserialize)]
struct Term {
    t: String,
    c: String,
    s: i64,
    #[serde(default)]
    x: bool,
    #[serde(default)]
    n: Option<String>,
    #[serde(default)]
    sx: Option<Vec<String>>,
    /// The suffixes it may take: the lexicon's, then its own.
    #[serde(skip)]
    suffixes: Vec<String>,
}

#[derive(Deserialize)]
struct Combo {
    all: Vec<Vec<String>>,
    #[serde(default)]
    none: Vec<Vec<String>>,
    c: String,
    s: i64,
}

#[derive(Deserialize)]
struct Source {
    levels: HashMap<String, Cut>,
    drop: Vec<(u32, u32)>,
    breaks: Vec<(u32, u32)>,
    symbols: String,
    leet: HashMap<String, String>,
    homoglyphs: HashMap<String, String>,
    suffixes: Vec<String>,
    you: Vec<String>,
    allow: Vec<String>,
    limits: Limits,
    sets: HashMap<String, Vec<String>>,
    terms: Vec<Term>,
    combos: Vec<Combo>,
    fold: HashMap<String, String>,
}

struct Lexicon {
    levels: HashMap<String, Cut>,
    drop: Vec<(u32, u32)>,
    breaks: Vec<(u32, u32)>,
    symbols: Vec<char>,
    leet: HashMap<char, String>,
    homoglyphs: HashMap<char, String>,
    fold: HashMap<char, String>,
    suffixes: Vec<String>,
    you: HashSet<String>,
    allow: HashSet<String>,
    limits: Limits,
    sets: HashMap<String, Vec<String>>,
    terms: Vec<Term>,
    combos: Vec<Combo>,
}

/// A table keyed by single characters: a key of more than one could never be looked up, as in the other libraries.
fn by_char(m: HashMap<String, String>) -> HashMap<char, String> {
    m.into_iter()
        .filter_map(|(k, v)| {
            let mut cs = k.chars();
            match (cs.next(), cs.next()) {
                (Some(c), None) => Some((c, v)),
                _ => None,
            }
        })
        .collect()
}

fn lexicon() -> &'static Lexicon {
    static LEXICON: OnceLock<Lexicon> = OnceLock::new();
    LEXICON.get_or_init(|| {
        let src: Source = serde_json::from_str(include_str!("automod_lexicon.json"))
            .expect("the automod's lexicon is written by automod/build.mjs");
        let mut terms = src.terms;
        for t in &mut terms {
            t.suffixes = src.suffixes.clone();
            if let Some(sx) = &t.sx {
                t.suffixes.extend(sx.iter().cloned());
            }
        }
        Lexicon {
            levels: src.levels,
            drop: src.drop,
            breaks: src.breaks,
            symbols: src.symbols.chars().collect(),
            leet: by_char(src.leet),
            homoglyphs: by_char(src.homoglyphs),
            fold: by_char(src.fold),
            suffixes: src.suffixes,
            you: src.you.into_iter().collect(),
            allow: src.allow.into_iter().collect(),
            limits: src.limits,
            sets: src.sets,
            terms,
            combos: src.combos,
        }
    })
}

// --- reading the words -------------------------------------------------------------------------------------------

fn within(cp: u32, ranges: &[(u32, u32)]) -> bool {
    ranges.iter().any(|&(a, b)| cp >= a && cp <= b)
}

/// Lower case for A–Z, Cyrillic and Greek capitals only: nothing else is lowered.
fn lower(c: char) -> char {
    let cp = c as u32;
    let l = if (0x41..=0x5a).contains(&cp) || (0x410..=0x42f).contains(&cp) {
        cp + 0x20
    } else if (0x400..=0x40f).contains(&cp) {
        cp + 0x50
    } else if (0x391..=0x3a9).contains(&cp) && cp != 0x3a2 {
        cp + 0x20
    } else {
        cp
    };
    char::from_u32(l).unwrap_or(c)
}

/// Each character as it is compared: marks and invisible ones gone, wide ones narrow, accents off, lower case.
fn mapped(text: &str) -> String {
    let lex = lexicon();
    let mut out = String::with_capacity(text.len());
    for ch in text.chars() {
        let mut cp = ch as u32;
        if within(cp, &lex.drop) {
            continue;
        }
        if (0xff01..=0xff5e).contains(&cp) {
            cp -= 0xfee0;
        }
        let c = char::from_u32(cp).unwrap_or(ch);
        match lex.fold.get(&c) {
            Some(s) => out.extend(s.chars().map(lower)),
            None => out.push(lower(c)),
        }
    }
    out
}

/// ASCII white space: what ends a web address.
const SPACE: [char; 6] = [' ', '\t', '\n', '\r', '\u{c}', '\u{b}'];

/// Each web address as the one word `httplink`, and how many there were.
fn links_out(s: &str) -> (String, usize) {
    let mut text = String::with_capacity(s.len());
    let mut links = 0;
    let mut rest = s;
    while let Some(c) = rest.chars().next() {
        if rest.starts_with("http://") || rest.starts_with("https://") || rest.starts_with("www.") {
            let end = rest.find(SPACE).unwrap_or(rest.len());
            text.push_str(" httplink ");
            links += 1;
            rest = &rest[end..];
        } else {
            text.push(c);
            rest = &rest[c.len_utf8()..];
        }
    }
    (text, links)
}

fn is_latin(c: char) -> bool {
    c.is_ascii_lowercase()
}

fn is_letter(c: char) -> bool {
    is_latin(c) || c as u32 >= 0xc0
}

fn token_char(c: char) -> bool {
    let cp = c as u32;
    if is_latin(c) || c.is_ascii_digit() {
        return true;
    }
    if cp < 0x80 {
        return lexicon().symbols.contains(&c);
    }
    cp >= 0xc0 && !within(cp, &lexicon().breaks)
}

/// A text as the automod reads it.
struct Read {
    /// Its words, in order.
    tokens: Vec<String>,
    /// Letters written apart ("n i c e"), each run of three or more as one word.
    joined: Vec<String>,
    links: usize,
    mentions: usize,
}

fn read(text: &str) -> Read {
    let lex = lexicon();
    let (s, links) = links_out(&mapped(text));
    let mut raw: Vec<String> = vec![];
    let mut cur = String::new();
    for ch in s.chars() {
        if token_char(ch) {
            cur.push(ch);
        } else if !cur.is_empty() {
            raw.push(std::mem::take(&mut cur));
        }
    }
    if !cur.is_empty() {
        raw.push(cur);
    }
    let mut mentions = 0;
    let mut tokens: Vec<String> = vec![];
    for t in &raw {
        let mut t = t.as_str();
        if t.starts_with('@') {
            t = t.trim_start_matches('@');
            if t.is_empty() {
                continue;
            }
            mentions += 1;
        }
        if t.chars().any(is_latin) {
            let mut m = String::with_capacity(t.len());
            for c in t.chars() {
                match lex.homoglyphs.get(&c).or_else(|| lex.leet.get(&c)) {
                    Some(r) => m.push_str(r),
                    None => m.push(c),
                }
            }
            tokens.push(m);
        } else {
            let m: String = t.chars().filter(|c| !lex.symbols.contains(c)).collect();
            if !m.is_empty() {
                tokens.push(m);
            }
        }
    }
    let mut joined: Vec<String> = vec![];
    let mut run: Vec<&str> = vec![];
    for t in &tokens {
        let mut cs = t.chars();
        let one = matches!((cs.next(), cs.next()), (Some(c), None) if is_letter(c));
        if one {
            run.push(t);
        } else {
            if run.len() >= 3 {
                joined.push(run.concat());
            }
            run.clear();
        }
    }
    if run.len() >= 3 {
        joined.push(run.concat());
    }
    Read {
        tokens,
        joined,
        links,
        mentions,
    }
}

// --- matching ----------------------------------------------------------------------------------------------------

type Run = (char, usize);

fn runs(s: &str) -> Vec<Run> {
    let mut out: Vec<Run> = vec![];
    for c in s.chars() {
        match out.last_mut() {
            Some(last) if last.0 == c => last.1 += 1,
            _ => out.push((c, 1)),
        }
    }
    out
}

fn fits(tr: &[Run], at: usize, mr: &[Run]) -> bool {
    mr.iter()
        .enumerate()
        .all(|(k, &(c, n))| tr[at + k].0 == c && tr[at + k].1 >= n)
}

/// `token` is `term`, its letters repeated or not, with nothing after it but one of `suffixes`.
fn is_word(token: &str, term: &str, suffixes: &[String]) -> bool {
    if lexicon().allow.contains(token) {
        return false;
    }
    let tr = runs(token);
    let mr = runs(term);
    if tr.len() < mr.len() || !fits(&tr, 0, &mr) {
        return false;
    }
    let rest: String = tr[mr.len()..]
        .iter()
        .flat_map(|&(c, n)| std::iter::repeat_n(c, n))
        .collect();
    rest.is_empty() || suffixes.contains(&rest)
}

/// `term` is somewhere in `token`, its letters repeated or not.
fn holds(token: &str, term: &str) -> bool {
    if lexicon().allow.contains(token) {
        return false;
    }
    let tr = runs(token);
    let mr = runs(term);
    let mut i = 0;
    while i + mr.len() <= tr.len() {
        if fits(&tr, i, &mr) {
            return true;
        }
        i += 1;
    }
    false
}

/// `token` is `term` with some of its letters starred out ("n*gger"), two letters at least showing.
fn starred(token: &str, term: &str) -> bool {
    if !token.contains('*') {
        return false;
    }
    let a: Vec<char> = token.chars().collect();
    let b: Vec<char> = term.chars().collect();
    if a.len() != b.len() || a.iter().filter(|c| **c != '*').count() < 2 {
        return false;
    }
    a.iter().zip(&b).all(|(x, y)| *x == '*' || x == y)
}

fn word_is(token: &str, p: &str) -> bool {
    let lex = lexicon();
    if p == "*" {
        return true;
    }
    if p.starts_with('{') && p.ends_with('}') {
        let set = if p.len() >= 2 { &p[1..p.len() - 1] } else { "" };
        return lex
            .sets
            .get(set)
            .is_some_and(|ws| ws.iter().any(|w| is_word(token, w, &lex.suffixes)));
    }
    p.split('|').any(|alt| is_word(token, alt, &lex.suffixes))
}

/// Where the words of `pattern` follow one another in `tokens`: the words found, or `None`.
fn phrase_at(tokens: &[String], pattern: &[&str]) -> Option<String> {
    let mut i = 0;
    while i + pattern.len() <= tokens.len() {
        if pattern
            .iter()
            .enumerate()
            .all(|(k, p)| word_is(&tokens[i + k], p))
        {
            return Some(tokens[i..i + pattern.len()].join(" "));
        }
        i += 1;
    }
    None
}

/// The middle letters of a word hidden: "n****r".
fn hidden(word: &str) -> String {
    let c: Vec<char> = word.chars().collect();
    if c.len() <= 2 {
        return word.to_string();
    }
    let mut out = String::new();
    out.push(c[0]);
    out.extend(std::iter::repeat_n('*', c.len() - 2));
    out.push(c[c.len() - 1]);
    out
}

/// A word or phrase of `r`'s, as it was found there, or `None`.
fn found(r: &Read, t: &Term) -> Option<String> {
    if t.t.contains(' ') {
        let pattern: Vec<&str> = t.t.split(' ').collect();
        return phrase_at(&r.tokens, &pattern);
    }
    for tok in r.tokens.iter().chain(&r.joined) {
        if is_word(tok, &t.t, &t.suffixes)
            || (t.x && holds(tok, &t.t))
            || (t.s >= 3 && starred(tok, &t.t))
        {
            return Some(hidden(&t.t));
        }
    }
    None
}

/// One of a space's own words or phrases, read as a message's are.
fn own_found(r: &Read, word: &str) -> Option<String> {
    let lex = lexicon();
    let w = read(word).tokens;
    if w.is_empty() {
        return None;
    }
    if w.len() == 1 {
        return r
            .tokens
            .iter()
            .chain(&r.joined)
            .any(|tok| is_word(tok, &w[0], &lex.suffixes))
            .then(|| hidden(&w[0]));
    }
    let mut i = 0;
    while i + w.len() <= r.tokens.len() {
        if w.iter()
            .enumerate()
            .all(|(k, p)| is_word(&r.tokens[i + k], p, &[]))
        {
            return Some(w.join(" "));
        }
        i += 1;
    }
    None
}

fn add(reasons: &mut Vec<AutomodReason>, category: &str, severity: i64, matched: String) {
    if severity > 0 {
        reasons.push(AutomodReason {
            category: category.to_string(),
            severity: severity.min(u8::MAX as i64) as u8,
            matched,
        });
    }
}

/// What becomes of `text` under `rules` ([AutomodRules::default] where a space has none of its own).
pub fn check(text: &str, rules: &AutomodRules) -> Verdict {
    if rules.level == AutomodLevel::Off {
        return Verdict {
            action: AutomodAction::Allow,
            severity: 0,
            reasons: vec![],
        };
    }
    let lex = lexicon();
    let r = read(text);
    let mut reasons: Vec<AutomodReason> = vec![];
    for t in &lex.terms {
        if t.s <= 0 {
            continue;
        }
        if let Some(m) = found(&r, t) {
            add(&mut reasons, &t.c, t.s, m);
        }
    }
    for combo in &lex.combos {
        let any = |group: &Vec<String>| {
            r.tokens
                .iter()
                .any(|tok| group.iter().any(|w| is_word(tok, w, &lex.suffixes)))
        };
        if combo.all.iter().all(any) && !combo.none.iter().any(any) {
            add(&mut reasons, &combo.c, combo.s, "scam".into());
        }
    }
    if r.links >= lex.limits.links {
        add(&mut reasons, "spam", 2, "links".into());
    }
    if r.mentions >= lex.limits.mentions {
        add(&mut reasons, "spam", 3, "mentions".into());
    }
    let mut seen: HashMap<&str, usize> = HashMap::new();
    for tok in &r.tokens {
        if tok.chars().count() >= 2 {
            *seen.entry(tok.as_str()).or_default() += 1;
        }
    }
    if seen.values().any(|n| *n >= lex.limits.repeat) {
        add(&mut reasons, "spam", 2, "repeat".into());
    }
    for (words, severity) in [(&rules.hold, 3), (&rules.block, 4)] {
        for w in words {
            if let Some(m) = own_found(&r, w) {
                add(&mut reasons, "custom", severity, m);
            }
        }
    }
    // Abuse aimed at someone ("you", "ur", an @mention) weighs one more, up to held; never less than it was.
    if r.mentions > 0 || r.tokens.iter().any(|t| lex.you.contains(t)) {
        for x in reasons.iter_mut().filter(|x| x.category == "harassment") {
            if x.severity < 3 {
                x.severity += 1;
            }
        }
    }
    // Stable: findings of the same weight stay in the order found.
    reasons.sort_by(|a, b| b.severity.cmp(&a.severity));
    let severity = reasons.first().map_or(0, |r| r.severity);
    // Each thing found is weighed by its kind's own setting where the owner chose one, else by the level; the message
    // goes the hardest way any of them does.
    let cut = &lex.levels[rules.level.wire()];
    let action = reasons
        .iter()
        .map(|x| {
            rules.kinds.get(&x.category).copied().unwrap_or_else(|| {
                let s = x.severity as i64;
                if s >= cut.block {
                    AutomodAction::Block
                } else if s >= cut.hold {
                    AutomodAction::Hold
                } else {
                    AutomodAction::Allow
                }
            })
        })
        .max()
        .unwrap_or(AutomodAction::Allow);
    Verdict {
        action,
        severity,
        reasons,
    }
}

/// Whether `name` is one to show under `rules` ([AutomodRules::default] where a space has none of its own).
pub fn check_name(name: &str, rules: &AutomodRules) -> NameVerdict {
    let fine = NameVerdict {
        ok: true,
        category: None,
        matched: None,
    };
    if rules.level == AutomodLevel::Off || !rules.names {
        return fine;
    }
    let lex = lexicon();
    let r = read(name);
    let whole: String = r.tokens.concat();
    if whole.is_empty() {
        return fine;
    }
    let hit = |t: &str, how: &str, sx: &[String]| -> bool {
        let flat: String = t.split(' ').collect();
        if how == "sub" && flat.chars().count() >= 4 {
            return holds(&whole, &flat) || r.tokens.iter().any(|tok| holds(tok, &flat));
        }
        r.tokens.iter().any(|tok| is_word(tok, &flat, sx)) || is_word(&whole, &flat, sx)
    };
    for t in &lex.terms {
        let Some(how) = t.n.as_deref().filter(|n| !n.is_empty()) else {
            continue;
        };
        if t.t.contains('{') || rules.kinds.get(&t.c) == Some(&AutomodAction::Allow) {
            continue;
        }
        if hit(&t.t, how, &t.suffixes) {
            return NameVerdict {
                ok: false,
                category: Some(t.c.clone()),
                matched: Some(hidden(&t.t.split(' ').collect::<String>())),
            };
        }
    }
    for w in &rules.block {
        let flat: String = read(w).tokens.concat();
        if !flat.is_empty() && hit(&flat, "sub", &lex.suffixes) {
            return NameVerdict {
                ok: false,
                category: Some("custom".into()),
                matched: Some(hidden(&flat)),
            };
        }
    }
    fine
}

/// What a name not fit to show is shown as: "Member" and the first four letters of the id.
pub fn stand_in(id: &str) -> String {
    format!("Member {}", id.chars().take(4).collect::<String>())
}

// --- on the wire -------------------------------------------------------------------------------------------------

/// White space as JavaScript's `trim` sees it (WhiteSpace and LineTerminator), so a space's words are trimmed alike
/// everywhere: Rust's `trim` would also take U+0085 and leave U+FEFF.
fn js_space(c: char) -> bool {
    matches!(
        c,
        '\u{9}'..='\u{d}'
            | ' '
            | '\u{a0}'
            | '\u{1680}'
            | '\u{2000}'..='\u{200a}'
            | '\u{2028}'
            | '\u{2029}'
            | '\u{202f}'
            | '\u{205f}'
            | '\u{3000}'
            | '\u{feff}'
    )
}

fn js_trim(s: &str) -> &str {
    s.trim_matches(js_space)
}

/// A whole number, as JavaScript's `Number.isInteger` takes one (`3` or `3.0`).
pub(crate) fn int_of(v: &Value) -> Option<i64> {
    if let Some(i) = v.as_i64() {
        return Some(i);
    }
    let f = v.as_f64()?;
    (f.is_finite() && f.fract() == 0.0 && f.abs() < 9.2e18).then_some(f as i64)
}

fn hex_of_len(s: &str, n: usize) -> bool {
    s.len() == n && s.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}

fn signed_by(key_hex: &str, by: &str, bytes: &[u8], sig_hex: &str) -> bool {
    let (Ok(k), Ok(s)) = (hex::decode(key_hex), hex::decode(sig_hex)) else {
        return false;
    };
    crypto::id_of(&k) == by && crypto::verify(&k, bytes, &s)
}

/// A space's automod rules as its owner or an admin set them. On the wire: `{t: automod, a: {r, v, by, k, s}}`.
#[derive(Clone, Debug, PartialEq)]
pub struct SpaceAutomod {
    pub rules: AutomodRules,
    /// The newest wins; at the same version, the signature that sorts last.
    pub version: i64,
    pub by: String,
    pub by_key: String,
    pub sig: String,
}

impl SpaceAutomod {
    /// `ghost-hangout automod|` and `{c, r, v, by, k}`: naming the room, so rules can't be carried to another space.
    pub fn signed_bytes(
        room: &str,
        rules: &AutomodRules,
        version: i64,
        by: &str,
        by_key: &str,
    ) -> Vec<u8> {
        let body = json!({"c": room, "r": rules.to_json(), "v": version, "by": by, "k": by_key});
        format!("ghost-hangout automod|{body}").into_bytes()
    }

    /// Signs `rules` as every reader will read them ([AutomodRules::from_json] of [AutomodRules::to_json]: words
    /// trimmed, cut, empty ones left out), so the bytes signed are the bytes each reader rebuilds. Rules already so
    /// sign the same bytes.
    pub fn sign(room: &str, rules: AutomodRules, version: i64, keys: &Keys) -> SpaceAutomod {
        let rules = AutomodRules::from_json(&rules.to_json());
        let (by, by_key) = (keys.id(), keys.public_hex());
        let sig = keys.sign(&SpaceAutomod::signed_bytes(
            room, &rules, version, &by, &by_key,
        ));
        SpaceAutomod {
            rules,
            version,
            by,
            by_key,
            sig: hex::encode(sig),
        }
    }

    pub fn to_json(&self) -> Value {
        json!({"r": self.rules.to_json(), "v": self.version, "by": self.by, "k": self.by_key, "s": self.sig})
    }

    /// From the wire; `None` where a field is missing or the version is below 1. Not yet checked:
    /// [SpaceAutomod::trusted_for].
    pub fn from_json(j: &Value) -> Option<SpaceAutomod> {
        let o = j.as_object()?;
        let version = o.get("v").and_then(int_of).filter(|v| *v >= 1)?;
        let by = o.get("by")?.as_str()?;
        let k = o.get("k")?.as_str().filter(|k| hex_of_len(k, 66))?;
        let s = o.get("s")?.as_str().filter(|s| hex_of_len(s, 128))?;
        let r = o.get("r").filter(|r| r.is_object() || r.is_array())?;
        Some(SpaceAutomod {
            rules: AutomodRules::from_json(r),
            version,
            by: by.into(),
            by_key: k.into(),
            sig: s.into(),
        })
    }

    /// Signed by the key it names, in the space whose chat room is `room`; whether that key may set the rules is
    /// [SpaceAutomod::trusted_for].
    pub fn signed_in(&self, room: &str) -> bool {
        let bytes =
            SpaceAutomod::signed_bytes(room, &self.rules, self.version, &self.by, &self.by_key);
        signed_by(&self.by_key, &self.by, &bytes, &self.sig)
    }

    /// Signed by the key it names, that key the space owner's or an admin's ([Roster::can_manage]).
    pub fn trusted_for(&self, room: &str, roster: &Roster) -> bool {
        self.signed_in(room) && roster.can_manage(&self.by)
    }

    /// Whether these rules win over `than`: a higher version, or at the same version the signature that sorts last
    /// (two admins writing the same version at once settle alike on every device).
    pub fn newer_than(&self, than: Option<&SpaceAutomod>) -> bool {
        than.is_none_or(|c| {
            self.version > c.version || (self.version == c.version && self.sig > c.sig)
        })
    }
}

/// A moderator letting a held message through, as it stood at `edited` (0: never edited). `{m, e, by, k, s}`.
#[derive(Clone, Debug, PartialEq)]
pub struct AutomodApproval {
    /// The message's id.
    pub id: String,
    pub edited: u64,
    pub by: String,
    pub by_key: String,
    pub sig: String,
}

impl AutomodApproval {
    /// `ghost-hangout automod ok|` and `{c, m, e, by, k}`.
    pub fn signed_bytes(room: &str, id: &str, edited: u64, by: &str, by_key: &str) -> Vec<u8> {
        let body = json!({"c": room, "m": id, "e": edited, "by": by, "k": by_key});
        format!("ghost-hangout automod ok|{body}").into_bytes()
    }

    pub fn sign(room: &str, id: &str, edited: u64, keys: &Keys) -> AutomodApproval {
        let (by, by_key) = (keys.id(), keys.public_hex());
        let sig = keys.sign(&AutomodApproval::signed_bytes(
            room, id, edited, &by, &by_key,
        ));
        AutomodApproval {
            id: id.into(),
            edited,
            by,
            by_key,
            sig: hex::encode(sig),
        }
    }

    pub fn to_json(&self) -> Value {
        json!({"m": self.id, "e": self.edited, "by": self.by, "k": self.by_key, "s": self.sig})
    }

    /// From the wire; `None` where a field is missing. Not yet checked: [AutomodApproval::signed_in].
    pub fn from_json(j: &Value) -> Option<AutomodApproval> {
        let o = j.as_object()?;
        let m = o
            .get("m")?
            .as_str()
            .filter(|m| !m.is_empty() && m.chars().count() <= 64)?;
        let e = o.get("e").and_then(int_of).filter(|e| *e >= 0)?;
        let by = o.get("by")?.as_str()?;
        let k = o.get("k")?.as_str().filter(|k| hex_of_len(k, 66))?;
        let s = o.get("s")?.as_str().filter(|s| hex_of_len(s, 128))?;
        Some(AutomodApproval {
            id: m.into(),
            edited: e as u64,
            by: by.into(),
            by_key: k.into(),
            sig: s.into(),
        })
    }

    /// Signed by the key it names, in the space whose chat room is `room`.
    pub fn signed_in(&self, room: &str) -> bool {
        let bytes =
            AutomodApproval::signed_bytes(room, &self.id, self.edited, &self.by, &self.by_key);
        signed_by(&self.by_key, &self.by, &bytes, &self.sig)
    }

    /// Whether its signer may let `writer`'s messages through: the owner, or one who manages messages above them.
    pub fn counts_for(&self, writer: &str, roster: &Roster) -> bool {
        roster.is_owner(&self.by)
            || (roster.can(&self.by, Perm::ManageMessages) && roster.outranks(&self.by, writer))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::space::SpaceKind;

    fn vectors() -> Value {
        serde_json::from_str(include_str!("../../vectors/automod.json")).unwrap()
    }

    fn rules_of(c: &Value) -> AutomodRules {
        AutomodRules::from_json(c.get("rules").unwrap_or(&json!({})))
    }

    #[test]
    fn answers_the_vectors_messages() {
        let v = vectors();
        let cases = v["messages"].as_array().unwrap();
        assert!(!cases.is_empty());
        for c in cases {
            let text = c["text"].as_str().unwrap();
            let got = check(text, &rules_of(c));
            let mut categories: Vec<String> =
                got.reasons.iter().map(|r| r.category.clone()).collect();
            categories.sort();
            categories.dedup();
            let want: Vec<String> = c["categories"]
                .as_array()
                .unwrap()
                .iter()
                .map(|x| x.as_str().unwrap().to_string())
                .collect();
            assert_eq!(
                (got.action.wire(), got.severity as u64, categories),
                (
                    c["action"].as_str().unwrap(),
                    c["severity"].as_u64().unwrap(),
                    want
                ),
                "{text:?}"
            );
        }
    }

    #[test]
    fn answers_the_vectors_names() {
        let v = vectors();
        let cases = v["names"].as_array().unwrap();
        assert!(!cases.is_empty());
        for c in cases {
            let name = c["name"].as_str().unwrap();
            let got = check_name(name, &rules_of(c));
            assert_eq!(got.ok, c["ok"].as_bool().unwrap(), "{name:?}");
            if !got.ok {
                assert_eq!(got.category.as_deref(), c["category"].as_str(), "{name:?}");
            }
        }
    }

    #[test]
    fn rules_on_the_wire_keep_the_default_for_what_is_not_understood() {
        assert_eq!(
            AutomodRules::from_json(&Value::Null),
            AutomodRules::default()
        );
        assert_eq!(
            AutomodRules::from_json(&json!({"l": "loud", "n": "yes", "ai": "all"})),
            AutomodRules::default()
        );
        let r = AutomodRules::from_json(
            &json!({"l": "strict", "b": [" a ", 7, "", "b"], "h": ["c"], "n": false, "ai": "act"}),
        );
        assert_eq!(
            r,
            AutomodRules {
                level: AutomodLevel::Strict,
                block: vec!["a".into(), "b".into()],
                hold: vec!["c".into()],
                names: false,
                ai: AutomodAi::Act,
                kinds: BTreeMap::new(),
            }
        );
        assert_eq!(AutomodRules::from_json(&r.to_json()), r);
        let many: Vec<String> = (0..300).map(|i| format!("w{i}")).collect();
        assert_eq!(
            AutomodRules::from_json(&json!({"b": many})).block.len(),
            200
        );
        // Cut to 64 characters, not bytes.
        let long = "é".repeat(70);
        assert_eq!(
            AutomodRules::from_json(&json!({"h": [long]})).hold[0]
                .chars()
                .count(),
            64
        );
        // Trimmed as JavaScript trims: U+FEFF goes, U+0085 stays.
        let r = AutomodRules::from_json(&json!({"b": ["\u{feff}", "x\u{85}"]}));
        assert_eq!(r.block, vec!["x\u{85}".to_string()]);
    }

    #[test]
    fn a_reason_hides_the_middle_of_the_word_found() {
        let v = check("n1gg3r", &AutomodRules::default());
        assert_eq!(v.reasons[0].matched, "n****r");
        assert_eq!(stand_in("bc609618bfe8"), "Member bc60");
    }

    #[test]
    fn the_signed_rules_and_approval_byte_for_byte() {
        let core: Value = serde_json::from_str(include_str!("../../vectors/core.json")).unwrap();
        let v = vectors();
        let s = &v["signed"];
        let key = s["key"].as_u64().unwrap() as usize;
        let keys = Keys::from_hex(core["keys"][key]["scalar"].as_str().unwrap()).unwrap();
        let room = s["room"].as_str().unwrap();

        let a = SpaceAutomod::from_json(&s["rules"]["packet"]).unwrap();
        let bytes = SpaceAutomod::signed_bytes(room, &a.rules, a.version, &a.by, &a.by_key);
        assert_eq!(
            String::from_utf8(bytes).unwrap(),
            s["rules"]["bytes"].as_str().unwrap()
        );
        let roster = Roster::first(&keys.public_hex(), SpaceKind::Text);
        assert!(a.trusted_for(room, &roster));
        assert!(!a.trusted_for("another-room", &roster));
        assert_eq!(a.to_json(), s["rules"]["packet"]);
        // Signed here, the same bytes and a signature that checks out.
        let again = SpaceAutomod::sign(room, a.rules.clone(), a.version, &keys);
        assert!(again.trusted_for(room, &roster));
        // Only by a manager: someone else's key is not believed.
        let stranger = Keys::from_hex(core["keys"][1 - key]["scalar"].as_str().unwrap()).unwrap();
        assert!(
            !SpaceAutomod::sign(room, a.rules.clone(), a.version, &stranger)
                .trusted_for(room, &roster)
        );

        // Signed as a reader reads them: rules not yet normal are signed normalised, and believed once they come back.
        let rough = AutomodRules {
            block: vec![" a ".into(), String::new(), "\u{feff}b\u{feff}".into()],
            ..a.rules.clone()
        };
        let signed = SpaceAutomod::sign(room, rough, 4, &keys);
        assert_eq!(signed.rules.block, vec!["a".to_string(), "b".to_string()]);
        let back = SpaceAutomod::from_json(&signed.to_json()).unwrap();
        assert_eq!(back, signed);
        assert!(back.trusted_for(room, &roster));

        let ok = AutomodApproval::from_json(&s["approval"]["packet"]).unwrap();
        let bytes = AutomodApproval::signed_bytes(room, &ok.id, ok.edited, &ok.by, &ok.by_key);
        assert_eq!(
            String::from_utf8(bytes).unwrap(),
            s["approval"]["bytes"].as_str().unwrap()
        );
        assert!(ok.signed_in(room) && !ok.signed_in("another-room"));
        assert_eq!(ok.to_json(), s["approval"]["packet"]);
        assert!(ok.counts_for("0123456789abcdef0123456789abcdef", &roster));

        let k = SpaceAutomod::from_json(&s["kinds"]["packet"]).unwrap();
        let bytes = SpaceAutomod::signed_bytes(room, &k.rules, k.version, &k.by, &k.by_key);
        assert_eq!(
            String::from_utf8(bytes).unwrap(),
            s["kinds"]["bytes"].as_str().unwrap()
        );
        assert!(k.trusted_for(room, &roster));
        let want: BTreeMap<String, AutomodAction> = [
            ("threat", AutomodAction::Block),
            ("harassment", AutomodAction::Allow),
            ("profanity", AutomodAction::Hold),
        ]
        .into_iter()
        .map(|(k, a)| (k.to_string(), a))
        .collect();
        assert_eq!(k.rules.kinds, want);
        assert_eq!(k.to_json(), s["kinds"]["packet"]);
        assert_eq!(
            SpaceAutomod::sign(room, k.rules.clone(), k.version, &keys).to_json(),
            k.to_json()
        );
    }

    #[test]
    fn a_kind_set_on_its_own_only_the_kinds_only_the_actions_none_set_is_none_sent() {
        let r = AutomodRules::from_json(
            &json!({"cat": {"slur": "hold", "custom": "block", "spam": "loud", "toString": "block", "hate": 1}}),
        );
        assert_eq!(
            r.kinds,
            BTreeMap::from([("slur".to_string(), AutomodAction::Hold)])
        );
        assert_eq!(
            AutomodRules::from_json(&json!({"cat": ["slur"]})),
            AutomodRules::default()
        );
        assert!(AutomodRules::default().to_json().get("cat").is_none());
        let custom = AutomodRules {
            kinds: BTreeMap::from([("custom".to_string(), AutomodAction::Block)]),
            ..AutomodRules::default()
        };
        assert!(custom.to_json().get("cat").is_none());
        assert_eq!(AutomodRules::from_json(&r.to_json()), r);
        assert_eq!(
            r.clone()
                .with_kind("profanity", Some(AutomodAction::Block))
                .with_kind("slur", None)
                .with_kind("custom", Some(AutomodAction::Block))
                .kinds,
            BTreeMap::from([("profanity".to_string(), AutomodAction::Block)])
        );
        assert!(r
            .clone()
            .with_kind("threat", Some(AutomodAction::Block))
            .to_json()
            .to_string()
            .ends_with(r#""cat":{"slur":"hold","threat":"block"}}"#));
    }

    #[test]
    fn this_copy_of_the_lexicon_is_the_lexicons() {
        let mut copy: Value = serde_json::from_str(include_str!("automod_lexicon.json")).unwrap();
        let mut source: Value =
            serde_json::from_str(include_str!("../../automod/lexicon.json")).unwrap();
        copy.as_object_mut().unwrap().remove("fold");
        source.as_object_mut().unwrap().remove("about");
        assert_eq!(copy, source, "run node automod/build.mjs");
    }
}
