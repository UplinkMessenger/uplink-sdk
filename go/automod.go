package uplink

// Uplink's automod (../automod/README.md, step by step; js/src/automod.ts): whether a message is fine, held for
// review, or blocked, and whether a name is one to show, worked out the same way on every device and in every Uplink
// library from the lexicon in automod_lexicon.json (written by automod/build.mjs from automod/lexicon.json: edit that,
// never this copy). It is no language model: it reads words, after undoing the usual ways of hiding them (look-alike
// letters, accents, digits for letters, letters spaced out, letters repeated), and weighs what it finds. Swearing on
// its own is let through; slurs and hate are blocked; threats, targeted abuse and scams are held for a moderator, who
// may then let them through.
//
// Everything here counts in code points (runes), never bytes, as the other libraries do.

import (
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// AutomodLevel is how hard the automod looks: off, only the worst blocked, the default, or more held and blocked.
type AutomodLevel string

// The levels. Held at / blocked at: off never / never; relaxed never / 4; standard 3 / 4; strict 2 / 3.
const (
	AutomodOff      AutomodLevel = "off"
	AutomodRelaxed  AutomodLevel = "relaxed"
	AutomodStandard AutomodLevel = "standard"
	AutomodStrict   AutomodLevel = "strict"
)

// AutomodAction is what becomes of a message: shown, held for a moderator, or not shown at all.
type AutomodAction string

// The actions.
const (
	AutomodAllow AutomodAction = "allow"
	AutomodHold  AutomodAction = "hold"
	AutomodBlock AutomodAction = "block"
)

// AutomodCategory is why.
type AutomodCategory string

// The categories.
const (
	AutomodSlur       AutomodCategory = "slur"
	AutomodHate       AutomodCategory = "hate"
	AutomodThreat     AutomodCategory = "threat"
	AutomodSelfHarm   AutomodCategory = "selfharm"
	AutomodHarassment AutomodCategory = "harassment"
	AutomodSexual     AutomodCategory = "sexual"
	AutomodProfanity  AutomodCategory = "profanity"
	AutomodSpam       AutomodCategory = "spam"
	AutomodCustom     AutomodCategory = "custom"
)

// AutomodKinds are the kinds an owner may set one by one ([AutomodRules.Kinds]), in their order on the wire; a space's
// own words are set by its own lists.
var AutomodKinds = [...]AutomodCategory{AutomodSlur, AutomodHate, AutomodThreat, AutomodSelfHarm, AutomodHarassment,
	AutomodSexual, AutomodProfanity, AutomodSpam}

// AutomodAI is what a local model reviewing held messages may do: nothing, say what it thinks, or let through and
// take away.
type AutomodAI string

// What a local model may do.
const (
	AutomodAIOff     AutomodAI = "off"
	AutomodAISuggest AutomodAI = "suggest"
	AutomodAIAct     AutomodAI = "act"
)

// AutomodRules is a space's automod as its owner or an admin set it. Start from [AutomodDefault].
type AutomodRules struct {
	// Level is how hard it looks. One not understood is read as the standard level.
	Level AutomodLevel
	// Block and Hold are words or phrases of the space's own that are blocked, and that are held.
	Block, Hold []string
	// Names is whether names are looked at too: one that isn't fit is shown as [AutomodStandIn].
	Names bool
	// AI is what a local model reviewing held messages may do.
	AI AutomodAI
	// Kinds is what becomes of each kind of message ([AutomodKinds]) where the owner chose otherwise than the level
	// does: nil where none is set. Set one with [AutomodRules.WithKind].
	Kinds map[AutomodCategory]AutomodAction
}

// AutomodReason is one thing found. Match is the word found with its middle letters hidden, or the phrase as written.
type AutomodReason struct {
	Category AutomodCategory
	Severity int
	Match    string
}

// AutomodVerdict is what becomes of a text.
type AutomodVerdict struct {
	Action AutomodAction
	// Severity is 0 to 4: the worst found.
	Severity int
	// Reasons are what was found, the worst first.
	Reasons []AutomodReason
}

func (v AutomodVerdict) clone() AutomodVerdict {
	v.Reasons = slices.Clone(v.Reasons)
	return v
}

// AutomodNameVerdict is whether a name is one to show, and if not, why ("" where it is).
type AutomodNameVerdict struct {
	OK       bool
	Category AutomodCategory
	Match    string
}

// A space's own lists hold this many words each, of up to this many characters (code points).
const (
	AutomodWordsMost  = 200
	AutomodWordLength = 64
)

// AutomodDefault answers the rules a space has until its owner says otherwise: the standard level, names looked at,
// a local model only suggesting.
func AutomodDefault() AutomodRules {
	return AutomodRules{Level: AutomodStandard, Names: true, AI: AutomodAISuggest}
}

func validLevel(s string) bool {
	switch AutomodLevel(s) {
	case AutomodOff, AutomodRelaxed, AutomodStandard, AutomodStrict:
		return true
	}
	return false
}

func validAction(s string) bool {
	switch AutomodAction(s) {
	case AutomodAllow, AutomodHold, AutomodBlock:
		return true
	}
	return false
}

// actionRank orders the actions by how hard they are: block beats hold beats allow.
func actionRank(a AutomodAction) int {
	switch a {
	case AutomodHold:
		return 1
	case AutomodBlock:
		return 2
	}
	return 0
}

func validAI(s string) bool {
	switch AutomodAI(s) {
	case AutomodAIOff, AutomodAISuggest, AutomodAIAct:
		return true
	}
	return false
}

// JSON answers the rules on the wire: {l, b, h, n, ai}, in that order, then cat (each kind set, in [AutomodKinds]'
// order) where any is.
func (r AutomodRules) JSON() Obj {
	o := Obj{{"l", string(r.Level)}, {"b", slices.Clone(r.Block)}, {"h", slices.Clone(r.Hold)}, {"n", r.Names},
		{"ai", string(r.AI)}}
	var cat Obj
	for _, k := range AutomodKinds {
		if a, ok := r.Kinds[k]; ok && validAction(string(a)) {
			cat = append(cat, Field{string(k), string(a)})
		}
	}
	if len(cat) > 0 {
		o = append(o, Field{"cat", cat})
	}
	return o
}

// WithKind answers these rules with kind ([AutomodKinds]) set to action, or back to the level's way where action is
// "". r is left as it was.
func (r AutomodRules) WithKind(kind AutomodCategory, action AutomodAction) AutomodRules {
	r = r.clone()
	switch {
	case action == "":
		delete(r.Kinds, kind)
		if len(r.Kinds) == 0 {
			r.Kinds = nil
		}
	case slices.Contains(AutomodKinds[:], kind):
		if r.Kinds == nil {
			r.Kinds = map[AutomodCategory]AutomodAction{}
		}
		r.Kinds[kind] = action
	}
	return r
}

// clone answers a copy that shares no slice or map with r.
func (r AutomodRules) clone() AutomodRules {
	r.Block, r.Hold, r.Kinds = slices.Clone(r.Block), slices.Clone(r.Hold), maps.Clone(r.Kinds)
	return r
}

// getter answers how to read a key of a JSON object (an [Obj] or a map[string]any); every key reads nil where j is
// neither.
func getter(j any) (func(string) any, bool) {
	switch o := j.(type) {
	case Obj:
		return o.Get, true
	case map[string]any:
		return func(k string) any { return o[k] }, true
	}
	return func(string) any { return nil }, false
}

// AutomodRulesFromJSON reads rules from the wire (an [Obj] as [ParseJSON] reads it, or a map[string]any); what is
// missing or not understood is the default's. Words are trimmed, those left empty dropped, each cut to
// [AutomodWordLength] code points, and the first [AutomodWordsMost] kept. Of cat, only the kinds in [AutomodKinds] set
// to an action are kept.
func AutomodRulesFromJSON(j any) AutomodRules {
	get, _ := getter(j)
	words := func(v any) []string {
		var list []any
		switch x := v.(type) {
		case []any:
			list = x
		case []string:
			for _, s := range x {
				list = append(list, s)
			}
		}
		var out []string
		for _, x := range list {
			s, ok := x.(string)
			if !ok {
				continue
			}
			if s = jsTrim(s); s == "" {
				continue
			}
			out = append(out, firstRunes(s, AutomodWordLength))
		}
		if len(out) > AutomodWordsMost {
			out = out[:AutomodWordsMost]
		}
		return out
	}
	r := AutomodDefault()
	if l, ok := get("l").(string); ok && validLevel(l) {
		r.Level = AutomodLevel(l)
	}
	r.Block = words(get("b"))
	r.Hold = words(get("h"))
	if n, ok := get("n").(bool); ok {
		r.Names = n
	}
	if ai, ok := get("ai").(string); ok && validAI(ai) {
		r.AI = AutomodAI(ai)
	}
	if cat, ok := getter(get("cat")); ok {
		for _, k := range AutomodKinds {
			if a, ok := cat(string(k)).(string); ok && validAction(a) {
				if r.Kinds == nil {
					r.Kinds = map[AutomodCategory]AutomodAction{}
				}
				r.Kinds[k] = AutomodAction(a)
			}
		}
	}
	return r
}

// normalized answers the rules as every reader reads them off the wire: what is signed must be what is read back.
func (r AutomodRules) normalized() AutomodRules { return AutomodRulesFromJSON(r.JSON()) }

// jsTrim trims what JavaScript's String.prototype.trim does: its white space and line ends, no more and no less (Go's
// strings.TrimSpace differs at U+0085 and U+FEFF), so that rules read here are the rules signed there.
func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// --- the lexicon ---------------------------------------------------------------------------------------------------

//go:embed automod_lexicon.json
var automodLexiconJSON []byte

type amRun struct {
	c rune
	n int
}

// amWord is a word as the automod compares it: the word, and its runs of one letter.
type amWord struct {
	s string
	r []amRun
}

func wordOf(s string) amWord { return amWord{s, runsOf(s)} }

func runsOf(s string) []amRun {
	var out []amRun
	for _, c := range s {
		if n := len(out); n > 0 && out[n-1].c == c {
			out[n-1].n++
		} else {
			out = append(out, amRun{c, 1})
		}
	}
	return out
}

// amPattern is one word of a phrase: any word ("*"), or any of its alternatives ("a|b", or a "{set}"'s words).
type amPattern struct {
	any  bool
	alts [][]amRun
}

type amTerm struct {
	t      string
	c      AutomodCategory
	s      int
	x      bool
	n      string
	sx     []string // the default suffixes and the term's own
	runs   []amRun
	phrase []amPattern // where the term has spaces
	hidden string
	// For names: the term with its spaces taken out.
	flat     []amRun
	flatLen  int
	flatShow string
	set      bool // holds a "{set}": never a name's
}

type amCombo struct {
	all, none [][][]amRun
	c         AutomodCategory
	s         int
}

type amLevel struct{ hold, block int }

type amLexicon struct {
	levels       map[AutomodLevel]amLevel
	drop, breaks [][2]rune
	symbols      string
	leet, glyphs map[rune]string
	fold         map[rune]string
	allow, you   map[string]bool
	suffixes     []string
	terms        []amTerm
	combos       []amCombo
	links        int
	mentions     int
	repeat       int
}

var (
	lexOnce sync.Once
	lex     *amLexicon
)

func automodLexicon() *amLexicon {
	lexOnce.Do(func() {
		var raw struct {
			Levels map[string]struct {
				Hold  int `json:"hold"`
				Block int `json:"block"`
			} `json:"levels"`
			Drop       [][2]rune           `json:"drop"`
			Breaks     [][2]rune           `json:"breaks"`
			Symbols    string              `json:"symbols"`
			Leet       map[string]string   `json:"leet"`
			Homoglyphs map[string]string   `json:"homoglyphs"`
			Fold       map[string]string   `json:"fold"`
			Suffixes   []string            `json:"suffixes"`
			You        []string            `json:"you"`
			Allow      []string            `json:"allow"`
			Sets       map[string][]string `json:"sets"`
			Limits     struct {
				Links    int `json:"links"`
				Mentions int `json:"mentions"`
				Repeat   int `json:"repeat"`
			} `json:"limits"`
			Terms []struct {
				T  string   `json:"t"`
				C  string   `json:"c"`
				S  int      `json:"s"`
				X  bool     `json:"x"`
				N  string   `json:"n"`
				Sx []string `json:"sx"`
			} `json:"terms"`
			Combos []struct {
				All  [][]string `json:"all"`
				None [][]string `json:"none"`
				C    string     `json:"c"`
				S    int        `json:"s"`
			} `json:"combos"`
		}
		if err := json.Unmarshal(automodLexiconJSON, &raw); err != nil {
			panic("uplink: the automod's lexicon: " + err.Error())
		}
		byChar := func(m map[string]string) map[rune]string {
			out := make(map[rune]string, len(m))
			for k, v := range m {
				if r, size := utf8.DecodeRuneInString(k); size == len(k) && size > 0 {
					out[r] = v
				}
			}
			return out
		}
		setOf := func(l []string) map[string]bool {
			out := make(map[string]bool, len(l))
			for _, w := range l {
				out[w] = true
			}
			return out
		}
		l := &amLexicon{
			levels:   map[AutomodLevel]amLevel{},
			drop:     raw.Drop,
			breaks:   raw.Breaks,
			symbols:  raw.Symbols,
			leet:     byChar(raw.Leet),
			glyphs:   byChar(raw.Homoglyphs),
			fold:     byChar(raw.Fold),
			allow:    setOf(raw.Allow),
			you:      setOf(raw.You),
			suffixes: raw.Suffixes,
			links:    raw.Limits.Links,
			mentions: raw.Limits.Mentions,
			repeat:   raw.Limits.Repeat,
		}
		for k, v := range raw.Levels {
			l.levels[AutomodLevel(k)] = amLevel{v.Hold, v.Block}
		}
		pattern := func(p string) amPattern {
			if p == "*" {
				return amPattern{any: true}
			}
			var words []string
			if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
				words = raw.Sets[p[1:len(p)-1]]
			} else {
				words = strings.Split(p, "|")
			}
			out := amPattern{}
			for _, w := range words {
				out.alts = append(out.alts, runsOf(w))
			}
			return out
		}
		for _, t := range raw.Terms {
			flat := strings.Join(strings.Split(t.T, " "), "")
			term := amTerm{t: t.T, c: AutomodCategory(t.C), s: t.S, x: t.X, n: t.N, sx: l.suffixes, runs: runsOf(t.T),
				hidden: hidden(t.T), flat: runsOf(flat), flatLen: utf8.RuneCountInString(flat), flatShow: hidden(flat),
				set: strings.Contains(t.T, "{")}
			if len(t.Sx) > 0 {
				term.sx = append(slices.Clone(l.suffixes), t.Sx...)
			}
			if strings.Contains(t.T, " ") {
				for _, p := range strings.Split(t.T, " ") {
					term.phrase = append(term.phrase, pattern(p))
				}
			}
			l.terms = append(l.terms, term)
		}
		groups := func(gs [][]string) [][][]amRun {
			out := make([][][]amRun, len(gs))
			for i, g := range gs {
				for _, w := range g {
					out[i] = append(out[i], runsOf(w))
				}
			}
			return out
		}
		for _, c := range raw.Combos {
			l.combos = append(l.combos, amCombo{all: groups(c.All), none: groups(c.None), c: AutomodCategory(c.C), s: c.S})
		}
		lex = l
	})
	return lex
}

// --- reading the words ---------------------------------------------------------------------------------------------

func withinRanges(cp rune, ranges [][2]rune) bool {
	for _, r := range ranges {
		if cp >= r[0] && cp <= r[1] {
			return true
		}
	}
	return false
}

// lower lowers only what the README says: A–Z, Cyrillic А–Я and Ѐ–Џ, Greek Α–Ω (not U+03A2).
func lower(cp rune) rune {
	switch {
	case cp >= 0x41 && cp <= 0x5a:
		return cp + 0x20
	case cp >= 0x410 && cp <= 0x42f:
		return cp + 0x20
	case cp >= 0x400 && cp <= 0x40f:
		return cp + 0x50
	case cp >= 0x391 && cp <= 0x3a9 && cp != 0x3a2:
		return cp + 0x20
	}
	return cp
}

// mapped answers each character as it is compared: marks and invisible ones gone, wide ones narrow, accents off,
// lower case.
func (l *amLexicon) mapped(text string) []rune {
	out := make([]rune, 0, len(text))
	for _, cp := range text {
		if withinRanges(cp, l.drop) {
			continue
		}
		if cp >= 0xff01 && cp <= 0xff5e {
			cp -= 0xfee0
		}
		if f, ok := l.fold[cp]; ok {
			for _, c := range f {
				out = append(out, lower(c))
			}
		} else {
			out = append(out, lower(cp))
		}
	}
	return out
}

func asciiSpace(c rune) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

func runesStartWith(s []rune, at int, prefix string) bool {
	for _, c := range prefix {
		if at >= len(s) || s[at] != c {
			return false
		}
		at++
	}
	return true
}

// linksOut answers s with each web address as the one word "httplink", and how many there were.
func linksOut(s []rune) ([]rune, int) {
	out := make([]rune, 0, len(s))
	links := 0
	for i := 0; i < len(s); {
		if runesStartWith(s, i, "http://") || runesStartWith(s, i, "https://") || runesStartWith(s, i, "www.") {
			j := i
			for j < len(s) && !asciiSpace(s[j]) {
				j++
			}
			out = append(out, []rune(" httplink ")...)
			links++
			i = j
		} else {
			out = append(out, s[i])
			i++
		}
	}
	return out, links
}

func isLatin(cp rune) bool  { return cp >= 'a' && cp <= 'z' }
func isLetter(cp rune) bool { return isLatin(cp) || cp >= 0xc0 }

func (l *amLexicon) tokenChar(cp rune) bool {
	if isLatin(cp) || (cp >= '0' && cp <= '9') {
		return true
	}
	if cp < 0x80 {
		return strings.ContainsRune(l.symbols, cp)
	}
	return cp >= 0xc0 && !withinRanges(cp, l.breaks)
}

// amRead is a text as the automod reads it.
type amRead struct {
	// tokens are its words, in order.
	tokens []amWord
	// joined are letters written apart ("n i c e"), each run of three or more as one word.
	joined   []amWord
	links    int
	mentions int
}

// all answers its words and then its joined words.
func (r *amRead) all() []amWord { return append(slices.Clip(r.tokens), r.joined...) }

func (l *amLexicon) read(text string) amRead {
	s, links := linksOut(l.mapped(text))
	var raw [][]rune
	var cur []rune
	for _, cp := range s {
		if l.tokenChar(cp) {
			cur = append(cur, cp)
		} else if len(cur) > 0 {
			raw = append(raw, cur)
			cur = nil
		}
	}
	if len(cur) > 0 {
		raw = append(raw, cur)
	}
	mentions := 0
	var tokens []string
	for _, t := range raw {
		if t[0] == '@' {
			for len(t) > 0 && t[0] == '@' {
				t = t[1:]
			}
			if len(t) == 0 {
				continue
			}
			mentions++
		}
		var b strings.Builder
		if slices.ContainsFunc(t, isLatin) {
			for _, c := range t {
				if g, ok := l.glyphs[c]; ok {
					b.WriteString(g)
				} else if x, ok := l.leet[c]; ok {
					b.WriteString(x)
				} else {
					b.WriteRune(c)
				}
			}
			tokens = append(tokens, b.String())
		} else {
			for _, c := range t {
				if !strings.ContainsRune(l.symbols, c) {
					b.WriteRune(c)
				}
			}
			if b.Len() > 0 {
				tokens = append(tokens, b.String())
			}
		}
	}
	r := amRead{links: links, mentions: mentions}
	for _, t := range tokens {
		r.tokens = append(r.tokens, wordOf(t))
	}
	var run []string
	closeRun := func() {
		if len(run) >= 3 {
			r.joined = append(r.joined, wordOf(strings.Join(run, "")))
		}
		run = nil
	}
	for _, t := range tokens {
		if c, size := utf8.DecodeRuneInString(t); size == len(t) && isLetter(c) {
			run = append(run, t)
		} else {
			closeRun()
		}
	}
	closeRun()
	return r
}

// --- matching ------------------------------------------------------------------------------------------------------

func fits(tr []amRun, at int, mr []amRun) bool {
	for k, m := range mr {
		if tr[at+k].c != m.c || tr[at+k].n < m.n {
			return false
		}
	}
	return true
}

func runsString(rs []amRun) string {
	var b strings.Builder
	for _, r := range rs {
		for range r.n {
			b.WriteRune(r.c)
		}
	}
	return b.String()
}

// isWord says whether w is the term, its letters repeated or not, with nothing after it but one of suffixes.
func (l *amLexicon) isWord(w amWord, term []amRun, suffixes []string) bool {
	if l.allow[w.s] {
		return false
	}
	if len(w.r) < len(term) || !fits(w.r, 0, term) {
		return false
	}
	rest := runsString(w.r[len(term):])
	return rest == "" || slices.Contains(suffixes, rest)
}

// holds says whether the term is somewhere in w, its letters repeated or not.
func (l *amLexicon) holds(w amWord, term []amRun) bool {
	if l.allow[w.s] {
		return false
	}
	for i := 0; i+len(term) <= len(w.r); i++ {
		if fits(w.r, i, term) {
			return true
		}
	}
	return false
}

// starred says whether w is term with some of its letters starred out ("n*gger"), two letters at least showing.
func starred(w amWord, term string) bool {
	if !strings.ContainsRune(w.s, '*') {
		return false
	}
	a, b := []rune(w.s), []rune(term)
	if len(a) != len(b) {
		return false
	}
	shown := 0
	for _, c := range a {
		if c != '*' {
			shown++
		}
	}
	if shown < 2 {
		return false
	}
	for i, c := range a {
		if c != '*' && c != b[i] {
			return false
		}
	}
	return true
}

func (l *amLexicon) wordIs(w amWord, p amPattern) bool {
	if p.any {
		return true
	}
	for _, alt := range p.alts {
		if l.isWord(w, alt, l.suffixes) {
			return true
		}
	}
	return false
}

func joinWords(ws []amWord) string {
	s := make([]string, len(ws))
	for i, w := range ws {
		s[i] = w.s
	}
	return strings.Join(s, " ")
}

// phraseAt answers the words where those of pattern follow one another in tokens.
func (l *amLexicon) phraseAt(tokens []amWord, pattern []amPattern) (string, bool) {
	for i := 0; i+len(pattern) <= len(tokens); i++ {
		ok := true
		for k, p := range pattern {
			if !l.wordIs(tokens[i+k], p) {
				ok = false
				break
			}
		}
		if ok {
			return joinWords(tokens[i : i+len(pattern)]), true
		}
	}
	return "", false
}

// hidden answers a word with its middle letters hidden: "n****r".
func hidden(word string) string {
	c := []rune(word)
	if len(c) <= 2 {
		return word
	}
	return string(c[0]) + strings.Repeat("*", len(c)-2) + string(c[len(c)-1])
}

// found answers the word or phrase of t's in r, as it was found there.
func (l *amLexicon) found(r *amRead, t *amTerm) (string, bool) {
	if t.phrase != nil {
		return l.phraseAt(r.tokens, t.phrase)
	}
	for _, w := range r.all() {
		if l.isWord(w, t.runs, t.sx) || (t.x && l.holds(w, t.runs)) || (t.s >= 3 && starred(w, t.t)) {
			return t.hidden, true
		}
	}
	return "", false
}

// ownFound answers one of a space's own words or phrases in r, read as a message's are.
func (l *amLexicon) ownFound(r *amRead, word string) (string, bool) {
	w := l.read(word).tokens
	switch len(w) {
	case 0:
		return "", false
	case 1:
		for _, tok := range r.all() {
			if l.isWord(tok, w[0].r, l.suffixes) {
				return hidden(w[0].s), true
			}
		}
		return "", false
	}
	for i := 0; i+len(w) <= len(r.tokens); i++ {
		ok := true
		for k, p := range w {
			if !l.isWord(r.tokens[i+k], p.r, nil) {
				ok = false
				break
			}
		}
		if ok {
			return joinWords(w), true
		}
	}
	return "", false
}

// AutomodCheck answers what becomes of text under rules ([AutomodDefault] for a space that has set none).
func AutomodCheck(text string, rules AutomodRules) AutomodVerdict {
	if rules.Level == AutomodOff {
		return AutomodVerdict{Action: AutomodAllow}
	}
	l := automodLexicon()
	r := l.read(text)
	var reasons []AutomodReason
	add := func(category AutomodCategory, severity int, match string) {
		if severity > 0 {
			reasons = append(reasons, AutomodReason{category, severity, match})
		}
	}
	for i := range l.terms {
		t := &l.terms[i]
		if t.s <= 0 {
			continue
		}
		if m, ok := l.found(&r, t); ok {
			add(t.c, t.s, m)
		}
	}
	anyOf := func(group [][]amRun) bool {
		for _, tok := range r.tokens {
			for _, w := range group {
				if l.isWord(tok, w, l.suffixes) {
					return true
				}
			}
		}
		return false
	}
	for _, combo := range l.combos {
		if !slices.ContainsFunc(combo.all, func(g [][]amRun) bool { return !anyOf(g) }) &&
			!slices.ContainsFunc(combo.none, anyOf) {
			add(combo.c, combo.s, "scam")
		}
	}
	if r.links >= l.links {
		add(AutomodSpam, 2, "links")
	}
	if r.mentions >= l.mentions {
		add(AutomodSpam, 3, "mentions")
	}
	seen := map[string]int{}
	for _, tok := range r.tokens {
		if utf8.RuneCountInString(tok.s) >= 2 {
			seen[tok.s]++
		}
	}
	for _, n := range seen {
		if n >= l.repeat {
			add(AutomodSpam, 2, "repeat")
			break
		}
	}
	for _, own := range []struct {
		words    []string
		severity int
	}{{rules.Hold, 3}, {rules.Block, 4}} {
		for _, w := range own.words {
			if m, ok := l.ownFound(&r, w); ok {
				add(AutomodCustom, own.severity, m)
			}
		}
	}
	// Abuse aimed at someone ("you", "ur", an @mention) weighs one more, up to held; never less.
	if r.mentions > 0 || slices.ContainsFunc(r.tokens, func(t amWord) bool { return l.you[t.s] }) {
		for i := range reasons {
			if reasons[i].Category == AutomodHarassment {
				reasons[i].Severity = max(reasons[i].Severity, min(reasons[i].Severity+1, 3))
			}
		}
	}
	sort.SliceStable(reasons, func(i, j int) bool { return reasons[i].Severity > reasons[j].Severity })
	severity := 0
	if len(reasons) > 0 {
		severity = reasons[0].Severity
	}
	lv, ok := l.levels[rules.Level]
	if !ok {
		lv = l.levels[AutomodStandard]
	}
	// Each thing found is weighed by its kind's own setting where the owner chose one, else by the level; the message
	// goes the hardest way any of them does.
	action := AutomodAllow
	for _, x := range reasons {
		a, set := rules.Kinds[x.Category]
		if !set || !validAction(string(a)) {
			a = AutomodAllow
			if x.Severity >= lv.block {
				a = AutomodBlock
			} else if x.Severity >= lv.hold {
				a = AutomodHold
			}
		}
		if actionRank(a) > actionRank(action) {
			action = a
		}
	}
	return AutomodVerdict{Action: action, Severity: severity, Reasons: reasons}
}

// AutomodCheckName answers whether name is one to show under rules ([AutomodDefault] for a space that has set none).
func AutomodCheckName(name string, rules AutomodRules) AutomodNameVerdict {
	fine := AutomodNameVerdict{OK: true}
	if rules.Level == AutomodOff || !rules.Names {
		return fine
	}
	l := automodLexicon()
	r := l.read(name)
	parts := make([]string, len(r.tokens))
	for i, t := range r.tokens {
		parts[i] = t.s
	}
	whole := wordOf(strings.Join(parts, ""))
	if whole.s == "" {
		return fine
	}
	hit := func(flat []amRun, flatLen int, how string, sx []string) bool {
		if how == "sub" && flatLen >= 4 {
			return l.holds(whole, flat) || slices.ContainsFunc(r.tokens, func(t amWord) bool { return l.holds(t, flat) })
		}
		return slices.ContainsFunc(r.tokens, func(t amWord) bool { return l.isWord(t, flat, sx) }) ||
			l.isWord(whole, flat, sx)
	}
	for i := range l.terms {
		t := &l.terms[i]
		if t.n == "" || t.set || rules.Kinds[t.c] == AutomodAllow {
			continue
		}
		if hit(t.flat, t.flatLen, t.n, t.sx) {
			return AutomodNameVerdict{Category: t.c, Match: t.flatShow}
		}
	}
	for _, w := range rules.Block {
		tokens := l.read(w).tokens
		var b strings.Builder
		for _, t := range tokens {
			b.WriteString(t.s)
		}
		flat := b.String()
		if flat != "" && hit(runsOf(flat), utf8.RuneCountInString(flat), "sub", l.suffixes) {
			return AutomodNameVerdict{Category: AutomodCustom, Match: hidden(flat)}
		}
	}
	return fine
}

// AutomodStandIn answers what a name not fit to show is shown as: "Member" and the first four letters of the id.
func AutomodStandIn(id string) string { return "Member " + firstRunes(id, 4) }

// --- the signed pieces ---------------------------------------------------------------------------------------------
//
// Kept beside the roster as a space's description is, never in it: an older build rebuilds a roster's signed bytes
// from the fields it knows, so a new field there would have it refuse every roster.

func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// jsInteger answers a whole number as JavaScript's Number.isInteger takes one: 3 and 3.0 alike.
func jsInteger(v any) (int64, bool) {
	if n, ok := v.(json.Number); ok {
		if i, err := strconv.ParseInt(string(n), 10, 64); err == nil {
			return i, true
		}
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
			return 0, false
		}
		return int64(f), true
	}
	return asInt(v)
}

// isObject says whether v is what JavaScript calls an object (an array too), and not null.
func isObject(v any) bool {
	switch v.(type) {
	case Obj, map[string]any, []any:
		return true
	}
	return false
}

// utf16Len answers a string's length as JavaScript counts it.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func signedBy(keyHex, by string, message []byte, sigHex string) bool {
	k, err1 := hex.DecodeString(keyHex)
	sig, err2 := hex.DecodeString(sigHex)
	return err1 == nil && err2 == nil && IDOf(k) == by && Verify(k, message, sig)
}

// SpaceAutomod is a space's automod rules as its owner or an admin set them, numbered and signed. On the wire:
// {t: "automod", a: {r, v, by, k, s}}.
type SpaceAutomod struct {
	Rules AutomodRules
	// Version: the newest wins; at the same version, the signature that sorts last.
	Version int64
	// By, ByKey and Sig are who signed it, their public key and the signature.
	By, ByKey, Sig string
}

// SpaceAutomodSignedBytes answers what is signed: "ghost-hangout automod|" and {c, r, v, by, k}, naming the room so
// rules can't be carried to another space.
func SpaceAutomodSignedBytes(room string, rules AutomodRules, version int64, by, byKey string) []byte {
	body := Obj{{"c", room}, {"r", rules.JSON()}, {"v", version}, {"by", by}, {"k", byKey}}
	return append([]byte("ghost-hangout automod|"), JSON(body)...)
}

// SignSpaceAutomod signs rules (as every reader will read them) as version, for the space whose chat room is room.
func SignSpaceAutomod(room string, rules AutomodRules, version int64, keys *Keys) *SpaceAutomod {
	rules = rules.normalized()
	sig := keys.Sign(SpaceAutomodSignedBytes(room, rules, version, keys.ID(), keys.PublicHex()))
	return &SpaceAutomod{Rules: rules, Version: version, By: keys.ID(), ByKey: keys.PublicHex(), Sig: hex.EncodeToString(sig)}
}

// SignedBytes answers what it signs, in the space whose chat room is room.
func (a *SpaceAutomod) SignedBytes(room string) []byte {
	return SpaceAutomodSignedBytes(room, a.Rules, a.Version, a.By, a.ByKey)
}

// JSON answers it as said: {r, v, by, k, s}.
func (a *SpaceAutomod) JSON() Obj {
	return Obj{{"r", a.Rules.JSON()}, {"v", a.Version}, {"by", a.By}, {"k", a.ByKey}, {"s", a.Sig}}
}

// SpaceAutomodFromJSON reads it from the wire; nil where a field is missing or the version is below 1. Not yet checked:
// [SpaceAutomod.TrustedFor].
func SpaceAutomodFromJSON(j any) *SpaceAutomod {
	o, ok := j.(Obj)
	if !ok {
		return nil
	}
	v, ok := jsInteger(o.Get("v"))
	by, ok2 := o.Str("by")
	k, _ := o.Str("k")
	s, _ := o.Str("s")
	if !ok || v < 1 || !ok2 || !isLowerHex(k, 66) || !isLowerHex(s, 128) || !isObject(o.Get("r")) {
		return nil
	}
	return &SpaceAutomod{Rules: AutomodRulesFromJSON(o.Get("r")), Version: v, By: by, ByKey: k, Sig: s}
}

// SignedIn says whether it is signed by the key it names, in the space whose chat room is room.
func (a *SpaceAutomod) SignedIn(room string) bool {
	return signedBy(a.ByKey, a.By, a.SignedBytes(room), a.Sig)
}

// TrustedFor says whether it is signed by the key it names, in the space whose chat room is room, and that key the
// owner's or an admin's ([Roster.CanManage]).
func (a *SpaceAutomod) TrustedFor(room string, roster *Roster) bool {
	return roster.CanManage(a.By) && a.SignedIn(room)
}

func (a *SpaceAutomod) clone() *SpaceAutomod {
	c := *a
	c.Rules = a.Rules.clone()
	return &c
}

// AutomodApproval is a moderator letting a held message through, as it stood when edited at Edited (0: never edited).
// On the wire: {t: "amok", a: {m, e, by, k, s}}.
type AutomodApproval struct {
	ID     string
	Edited uint64
	// By, ByKey and Sig are who signed it, their public key and the signature.
	By, ByKey, Sig string
}

// AutomodApprovalSignedBytes answers what is signed: "ghost-hangout automod ok|" and {c, m, e, by, k}.
func AutomodApprovalSignedBytes(room, id string, edited uint64, by, byKey string) []byte {
	body := Obj{{"c", room}, {"m", id}, {"e", edited}, {"by", by}, {"k", byKey}}
	return append([]byte("ghost-hangout automod ok|"), JSON(body)...)
}

// SignAutomodApproval signs letting message id through as it stood when edited at edited, in the space whose chat
// room is room.
func SignAutomodApproval(room, id string, edited uint64, keys *Keys) *AutomodApproval {
	sig := keys.Sign(AutomodApprovalSignedBytes(room, id, edited, keys.ID(), keys.PublicHex()))
	return &AutomodApproval{ID: id, Edited: edited, By: keys.ID(), ByKey: keys.PublicHex(), Sig: hex.EncodeToString(sig)}
}

// SignedBytes answers what it signs, in the space whose chat room is room.
func (a *AutomodApproval) SignedBytes(room string) []byte {
	return AutomodApprovalSignedBytes(room, a.ID, a.Edited, a.By, a.ByKey)
}

// JSON answers it as said: {m, e, by, k, s}.
func (a *AutomodApproval) JSON() Obj {
	return Obj{{"m", a.ID}, {"e", a.Edited}, {"by", a.By}, {"k", a.ByKey}, {"s", a.Sig}}
}

// AutomodApprovalFromJSON reads it from the wire; nil where a field is missing or wrong.
func AutomodApprovalFromJSON(j any) *AutomodApproval {
	o, ok := j.(Obj)
	if !ok {
		return nil
	}
	m, ok := o.Str("m")
	if !ok || m == "" || utf16Len(m) > 64 {
		return nil
	}
	e, ok := jsInteger(o.Get("e"))
	by, ok2 := o.Str("by")
	k, _ := o.Str("k")
	s, _ := o.Str("s")
	if !ok || e < 0 || !ok2 || !isLowerHex(k, 66) || !isLowerHex(s, 128) {
		return nil
	}
	return &AutomodApproval{ID: m, Edited: uint64(e), By: by, ByKey: k, Sig: s}
}

// SignedIn says whether it is signed by the key it names, in the space whose chat room is room.
func (a *AutomodApproval) SignedIn(room string) bool {
	return signedBy(a.ByKey, a.By, a.SignedBytes(room), a.Sig)
}

// CountsFor says whether its signer may let writer's messages through: the owner, or one who manages messages above
// them.
func (a *AutomodApproval) CountsFor(writer string, roster *Roster) bool {
	return roster.IsOwner(a.By) || (roster.Can(a.By, PermManageMessages) && roster.Outranks(a.By, writer))
}
