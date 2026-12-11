package uplink

// Embeds (core/src/embed.rs): cards in a message, made by an app built on Uplink. A trade, an order, a match, a
// listing: a title, a few words, facts in a row, a link and buttons, and the app's own data, which its own screens read
// to open the thing the card is about. A message carries them in "em", a list of at most [EmbedsMost].
//
// Every library and the app read a card the same way, held by vectors/core.json:
//
//   - "k", its kind: the app's own word for what it is, [a-z0-9][a-z0-9_.-]{0,31}; anything else reads as "card".
//   - "ti" title (120 characters at most), "ds" words (1000), "ft" a footer (120): trimmed, cut where longer.
//   - "u", the link the card opens, and an action's "u": https:// only, 1024 characters at most, no white space,
//     control or format characters, and no "@" in its host; anything else is left off. Nothing in a card can start another program on the reader's device.
//   - "c", an accent colour, #rrggbb (written in small letters).
//   - "fl", facts: the first 8 with words in "v" (200), each with a name "n" (40).
//   - "ac", buttons: the first 3 with a label "l" (40) and a link "u" or an id "id" ([A-Za-z0-9_.:-]{1,64}) for the
//     app to act on.
//   - "d", the app's own data: a JSON object of 2048 bytes at most, written compactly.
//   - A card with no title, words, facts or link is left off.
//
// A message with cards says its words in "w", and in "x" a line for each card and then the words: what a reader that
// doesn't know cards (an older build of the app) shows.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The most cards in a message, and what a card holds at most.
const (
	EmbedsMost           = 4
	EmbedTitleMost       = 120
	EmbedDescriptionMost = 1000
	EmbedFooterMost      = 120
	EmbedFieldNameMost   = 40
	EmbedFieldValueMost  = 200
	EmbedLabelMost       = 40
	EmbedLinkMost        = 1024
	EmbedFieldsMost      = 8
	EmbedActionsMost     = 3
	EmbedDataMost        = 2048
	// MessageMost is the most bytes in a message as said, to go in one of the hub's packets (64 KB, sealed) and one
	// lot of a history.
	MessageMost = 48_000
)

// EmbedField is a fact on a card: "Entry", "64,200".
type EmbedField struct {
	Name, Value string
}

// EmbedAction is a button on a card: its label, and the link it opens or the id the app acts on (or both; "" where
// none).
type EmbedAction struct {
	Label, Link, ID string
}

// Embed is a card in a message. Strings are "" where it has none.
type Embed struct {
	// Kind is the app's word for what it is: "trade".
	Kind        string
	Title       string
	Description string
	// Link is what the card opens: https:// only.
	Link string
	// Color is an accent colour, #rrggbb.
	Color   string
	Fields  []EmbedField
	Actions []EmbedAction
	Footer  string
	// Data is the app's own data, what its screens need to open the thing: an [Obj] or a map[string]any to send, an
	// [Obj] as read; nil where none.
	Data any
}

var (
	embedKind     = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)
	embedActionID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	embedColor    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

func textOf(j any, key string, most int) string {
	o, ok := j.(Obj)
	if !ok {
		return ""
	}
	s, _ := o.Str(key)
	return cutText(s, most)
}

// EmbedLink answers s where it may be a card's link: https:// and something after, short enough, no white
// space, control or format characters, a host with no "@" in it (https://bank.example@evil.example/ opens
// evil.example), and no backslash; "" where not. The host is there: a browser skips more slashes, so
// https:///bank.example@evil.example/ opens evil.example too.
func EmbedLink(s string) string {
	t := strings.TrimSpace(s)
	if len(t) <= 8 || !strings.EqualFold(t[:8], "https://") || utf8.RuneCountInString(t) > EmbedLinkMost {
		return ""
	}
	for _, r := range t {
		if r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) || IsFormat(r) {
			return ""
		}
	}
	host := t[8:]
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if host == "" || strings.Contains(host, "@") {
		return ""
	}
	return t
}

func embedData(v any) (any, bool) {
	switch v.(type) {
	case Obj, map[string]any:
		return v, len(JSON(v)) <= EmbedDataMost
	}
	return nil, false
}

// EmbedFromJSON reads a card from what came, as much of it as a card may hold; false where it is not one.
func EmbedFromJSON(v any) (Embed, bool) {
	j, ok := v.(Obj)
	if !ok {
		return Embed{}, false
	}
	e := Embed{Kind: "card"}
	if k, ok := j.Str("k"); ok && embedKind.MatchString(k) {
		e.Kind = k
	}
	e.Title = textOf(j, "ti", EmbedTitleMost)
	e.Description = textOf(j, "ds", EmbedDescriptionMost)
	e.Footer = textOf(j, "ft", EmbedFooterMost)
	if u, ok := j.Str("u"); ok {
		e.Link = EmbedLink(u)
	}
	if c, ok := j.Str("c"); ok && embedColor.MatchString(c) {
		e.Color = strings.ToLower(c)
	}
	if fl, ok := j.Get("fl").([]any); ok {
		for _, f := range fl {
			if len(e.Fields) >= EmbedFieldsMost {
				break
			}
			if value := textOf(f, "v", EmbedFieldValueMost); value != "" {
				e.Fields = append(e.Fields, EmbedField{Name: textOf(f, "n", EmbedFieldNameMost), Value: value})
			}
		}
	}
	if ac, ok := j.Get("ac").([]any); ok {
		for _, a := range ac {
			if len(e.Actions) >= EmbedActionsMost {
				break
			}
			o, ok := a.(Obj)
			if !ok {
				continue
			}
			act := EmbedAction{Label: textOf(o, "l", EmbedLabelMost)}
			if u, ok := o.Str("u"); ok {
				act.Link = EmbedLink(u)
			}
			if id, ok := o.Str("id"); ok && embedActionID.MatchString(id) {
				act.ID = id
			}
			if act.Label != "" && (act.Link != "" || act.ID != "") {
				e.Actions = append(e.Actions, act)
			}
		}
	}
	if d, ok := j.Get("d").(Obj); ok {
		if d, ok := embedData(d); ok {
			e.Data = d
		}
	}
	if e.Title == "" && e.Description == "" && len(e.Fields) == 0 && e.Link == "" {
		return Embed{}, false
	}
	return e, true
}

// EmbedsFromJSON reads the cards in a message's "em": the first [EmbedsMost] that read as cards.
func EmbedsFromJSON(em any) []Embed {
	l, _ := em.([]any)
	var out []Embed
	for _, j := range l {
		if len(out) >= EmbedsMost {
			break
		}
		if e, ok := EmbedFromJSON(j); ok {
			out = append(out, e)
		}
	}
	return out
}

// JSON answers the card as said in a message.
func (e Embed) JSON() Obj {
	j := Obj{{"k", e.Kind}}
	if e.Title != "" {
		j = append(j, Field{"ti", e.Title})
	}
	if e.Description != "" {
		j = append(j, Field{"ds", e.Description})
	}
	if e.Link != "" {
		j = append(j, Field{"u", e.Link})
	}
	if e.Color != "" {
		j = append(j, Field{"c", e.Color})
	}
	if len(e.Fields) > 0 {
		fl := make([]any, len(e.Fields))
		for i, f := range e.Fields {
			fl[i] = Obj{{"n", f.Name}, {"v", f.Value}}
		}
		j = append(j, Field{"fl", fl})
	}
	if len(e.Actions) > 0 {
		ac := make([]any, len(e.Actions))
		for i, a := range e.Actions {
			o := Obj{{"l", a.Label}}
			if a.Link != "" {
				o = append(o, Field{"u", a.Link})
			}
			if a.ID != "" {
				o = append(o, Field{"id", a.ID})
			}
			ac[i] = o
		}
		j = append(j, Field{"ac", ac})
	}
	if e.Footer != "" {
		j = append(j, Field{"ft", e.Footer})
	}
	if e.Data != nil {
		j = append(j, Field{"d", e.Data})
	}
	return j
}

// Check answers why the card can't be sent as it is, where it can't: what a reader would leave off is refused here
// instead, so a writer learns of it. Long words are cut, as a message's are.
func (e Embed) Check() error {
	if !embedKind.MatchString(e.Kind) {
		return fmt.Errorf("an embed's kind is a short lowercase word ([a-z0-9_.-], 32 at most), not %q", e.Kind)
	}
	if e.Link != "" && EmbedLink(e.Link) == "" {
		return fmt.Errorf("an embed's link is https:// only, 1024 characters at most, with no spaces or hidden characters and no @ in its host: %q", e.Link)
	}
	if e.Color != "" && !embedColor.MatchString(e.Color) {
		return fmt.Errorf("an embed's colour is #rrggbb, not %q", e.Color)
	}
	if len(e.Fields) > EmbedFieldsMost {
		return fmt.Errorf("an embed has %d fields at most", EmbedFieldsMost)
	}
	for _, f := range e.Fields {
		if strings.TrimSpace(f.Value) == "" {
			return errors.New("an embed's field needs a value")
		}
	}
	if len(e.Actions) > EmbedActionsMost {
		return fmt.Errorf("an embed has %d actions at most", EmbedActionsMost)
	}
	for _, a := range e.Actions {
		if strings.TrimSpace(a.Label) == "" {
			return errors.New("an embed's action needs a label")
		}
		if a.Link == "" && a.ID == "" {
			return errors.New("an embed's action needs a link or an id")
		}
		if a.Link != "" && EmbedLink(a.Link) == "" {
			return errors.New("an embed action's link is https:// only, 1024 characters at most, with no spaces or hidden characters and no @ in its host")
		}
		if a.ID != "" && !embedActionID.MatchString(a.ID) {
			return errors.New("an embed action's id is [A-Za-z0-9_.:-], 64 at most")
		}
	}
	if e.Data != nil {
		if _, ok := embedData(e.Data); !ok {
			return fmt.Errorf("an embed's data is a JSON object of %d bytes at most", EmbedDataMost)
		}
	}
	if strings.TrimSpace(e.Title) == "" && strings.TrimSpace(e.Description) == "" && len(e.Fields) == 0 && e.Link == "" {
		return errors.New("an embed needs a title, a description, a field or a link")
	}
	return nil
}

// Line answers the card's line for a reader that doesn't know cards: its title (or kind), and its link.
func (e Embed) Line() string {
	head := e.Title
	if head == "" {
		head = e.Kind
	}
	if e.Link != "" {
		return head + " · " + e.Link
	}
	return head
}

// EmbedFallback answers a message's "x" where it has cards: a line for each, then its words.
func EmbedFallback(text string, embeds []Embed) string {
	lines := make([]string, 0, len(embeds)+1)
	for _, e := range embeds {
		lines = append(lines, e.Line())
	}
	if text != "" {
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n")
}
