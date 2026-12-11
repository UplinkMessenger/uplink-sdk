package uplink

// A space's chat (lib/voice/hangout.dart, HangoutRoom; core/src/chat.rs): its room on the hub, sealed with the
// space's key, where messages, edits, deletions, the roster and moderation are said. Each packet is JSON with its kind
// in "t".
//
// History: the hub keeps the newest kept packets of a room (a message, an edit, a deletion, the roster) for whoever
// joins later; coming in, a device also asks ("sync?") for what it missed, and the one there with the lowest name
// answers ("hist"), so one copy comes back, not one from each.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Keep is the most messages kept here and handed to someone catching up.
const Keep = 5000

const answerMost = 1000

// The most bytes of messages put in one "hist" packet, so it fits the relay's 64 KB.
const histLot = 48_000

// ErrNothingToSend is Send's answer for words that are only spaces.
var ErrNothingToSend = errors.New("uplink: nothing to send")

// ErrNoSuchMessage is the answer for a message this chat doesn't hold.
var ErrNoSuchMessage = errors.New("uplink: no such message")

// Message is a message in a space's chat.
type Message struct {
	// ID is 16 hex digits, made by its writer.
	ID string
	// From is its writer's name on the hub, as the hub said it.
	From string
	// Name is the name its writer wrote under.
	Name string
	// Text is the words.
	Text string
	// At is when it was written, in milliseconds since 1970.
	At uint64
	// Edited is when it was last edited; 0 where never.
	Edited uint64
	// ReplyTo is the message it replies to; "" where none.
	ReplyTo string
	// Thread is the thread it is in, the id of the message the thread hangs from; "" where none.
	Thread string
	// Embeds are its cards ([Embed]): what an app built on Uplink put in it.
	Embeds []Embed
	// Raw is everything it said, for what this library doesn't read yet (files, stickers, polls…).
	Raw Obj
	// Automod is why the automod held or blocked it ([SpaceChat.Held]); nil where it didn't. On this install's own
	// message, held: the others see it only once a moderator lets it through.
	Automod *AutomodVerdict
}

// AutomodText answers what the automod reads of a message: its words, and its cards' titles and lines.
func AutomodText(m Message) string {
	parts := []string{m.Text}
	for _, e := range m.Embeds {
		parts = append(parts, e.Title, e.Description, e.Footer)
		for _, f := range e.Fields {
			parts = append(parts, f.Name+" "+f.Value)
		}
	}
	return strings.Join(parts, "\n")
}

// JSON answers the message as said in the room: who wrote it is not in it, since the hub says who sent it.
func (m Message) JSON() Obj {
	j := Obj{{"id", m.ID}, {"x", m.Text}, {"at", m.At}, {"n", m.Name}}
	if len(m.Embeds) > 0 {
		j.Set("x", EmbedFallback(m.Text, m.Embeds))
		em := make([]any, len(m.Embeds))
		for i, e := range m.Embeds {
			em[i] = e.JSON()
		}
		j = append(j, Field{"w", m.Text}, Field{"em", em})
	}
	if m.Edited != 0 {
		j = append(j, Field{"ed", m.Edited})
	}
	if m.ReplyTo != "" {
		j = append(j, Field{"rp", Obj{{"id", m.ReplyTo}}})
	}
	if m.Thread != "" {
		j = append(j, Field{"th", m.Thread})
	}
	return j
}

// MessageFromJSON reads a message from what from said; false where it is not one.
func MessageFromJSON(j Obj, from string) (Message, bool) {
	id, ok1 := j.Str("id")
	x, ok2 := j.Str("x")
	at, ok3 := j.Count("at")
	if !ok1 || !ok2 || !ok3 {
		return Message{}, false
	}
	embeds := EmbedsFromJSON(j.Get("em"))
	extras := j.Has("a") || j.Has("st") || j.Has("pl") || len(embeds) > 0
	text := x
	if extras {
		text, _ = j.Str("w")
	}
	text = strings.TrimSpace(text)
	if text == "" && !extras {
		return Message{}, false
	}
	m := Message{ID: id, From: from, Text: firstRunes(text, 4000), At: at, Embeds: embeds, Raw: j}
	if n, ok := j.Str("n"); ok {
		m.Name = strings.TrimSpace(n)
	}
	if ed, ok := j.Count("ed"); ok {
		m.Edited = ed
	}
	if rp, ok := j.Get("rp").(Obj); ok {
		m.ReplyTo, _ = rp.Str("id")
	}
	if th, ok := j.Str("th"); ok && th != "" && len(th) <= 64 && th != id {
		m.Thread = th
	}
	return m, true
}

func firstRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for k := range s {
		if i == n {
			return s[:k]
		}
		i++
	}
	return s
}

// What's kept of a message for catching someone up: all it said, and who said it.
func (m *Message) stored() Obj {
	j := slices.Clone(m.Raw)
	if j == nil {
		j = m.JSON()
	}
	j.Set("f", m.From)
	return j
}

// Editable says whether the message's words can be edited: words only, never a poll, a sticker, a plugin's note or a
// voice message. Only its writer edits it.
func (m Message) Editable() bool {
	vo, _ := m.Raw.Int("vo")
	return !(m.Raw.Has("pl") || m.Raw.Has("st") || m.Raw.Has("pn") || vo == 1)
}

// setText makes the words text, edited at, in what it says too, so a history handed on has them.
func (m *Message) setText(text string, at uint64) {
	m.Text, m.Edited = text, at
	if m.Raw == nil {
		return
	}
	if m.Raw.Has("a") || m.Raw.Has("st") || m.Raw.Has("pl") || len(m.Embeds) > 0 {
		m.Raw.Set("w", text)
	} else {
		m.Raw.Set("x", text)
	}
	m.Raw.Set("ed", at)
}

// mayDelete says whether by may take m away: its writer, the owner, or one above them with the right to manage
// messages.
func mayDelete(r *Roster, by string, m *Message) bool {
	return by == m.From || r.IsOwner(by) || (r.Can(by, PermManageMessages) && r.Outranks(by, m.From))
}

func (m *Message) copy() Message {
	c := *m
	c.Raw = slices.Clone(m.Raw)
	c.Embeds = slices.Clone(m.Embeds)
	if m.Automod != nil {
		v := m.Automod.clone()
		c.Automod = &v
	}
	return c
}

// Person is someone in a space's chat.
type Person struct {
	ID   string
	Name string
	// Username is their name in the directory; "" where they didn't say.
	Username string
}

// ChatEvent is what happens in a space's chat: one of the types below, or [ClosedEvent].
type ChatEvent interface{ chatEvent() }

type (
	// MessageEvent is a message, new or caught up on.
	MessageEvent struct{ Message Message }
	// EditedEvent is a message being edited.
	EditedEvent struct{ ID, Text string }
	// DeletedEvent is a message being taken away.
	DeletedEvent struct{ ID string }
	// HelloEvent is someone saying who they are.
	HelloEvent struct{ Person Person }
	// LeftEvent is someone leaving.
	LeftEvent struct{ ID string }
	// TypingEvent is someone starting or stopping typing.
	TypingEvent struct {
		ID string
		On bool
	}
	// RosterEvent is a newer roster being taken.
	RosterEvent struct{ Roster *Roster }
	// RemovedEvent is this install being put out of the space.
	RemovedEvent struct{ Banned bool }
	// HeldEvent is the automod holding or blocking a message ([SpaceChat.Held]); a moderator may let it through.
	HeldEvent struct {
		Message Message
		Verdict AutomodVerdict
	}
	// ReleasedEvent is a held message let through, by a moderator (or by its writer's edit): a [MessageEvent] follows.
	// For one's own, held as it went, it says the mark is gone (no [MessageEvent]: it was shown here all along).
	ReleasedEvent struct{ ID, By string }
	// AutomodEvent is the space's automod rules changing.
	AutomodEvent struct{ Rules AutomodRules }
)

// HeldMessage is a message the automod held or blocked, and why.
type HeldMessage struct {
	Message Message
	Verdict AutomodVerdict
}

// AutomodBlockedError is the answer for words the automod would block: they are not sent.
type AutomodBlockedError struct{ Verdict AutomodVerdict }

func (e *AutomodBlockedError) Error() string {
	why := "?"
	if len(e.Verdict.Reasons) > 0 {
		why = string(e.Verdict.Reasons[0].Category)
	}
	return "uplink: blocked by the automod: " + why
}

func (MessageEvent) chatEvent()  {}
func (EditedEvent) chatEvent()   {}
func (DeletedEvent) chatEvent()  {}
func (HelloEvent) chatEvent()    {}
func (LeftEvent) chatEvent()     {}
func (TypingEvent) chatEvent()   {}
func (RosterEvent) chatEvent()   {}
func (RemovedEvent) chatEvent()  {}
func (HeldEvent) chatEvent()     {}
func (ReleasedEvent) chatEvent() {}
func (AutomodEvent) chatEvent()  {}
func (ClosedEvent) chatEvent()   {}

func before(a, b *Message) bool {
	if a.At != b.At {
		return a.At < b.At
	}
	return a.ID < b.ID
}

// order is before as a comparison, for sorting.
func order(a, b *Message) int {
	switch {
	case before(a, b):
		return -1
	case before(b, a):
		return 1
	}
	return 0
}

func nowMs() uint64 { return uint64(time.Now().UnixMilli()) }

// The most edits and deletions held for messages not here yet.
const pendingKept = 200

// The most approvals kept for one message, one per signer; the most handed on in one amoks packet; the most signers
// whose rules are kept waiting.
const (
	approvalSigners = 8
	approvalLot     = 100
	rulesSigners    = 8
)

type pendingEdit struct {
	from, text string
	at         uint64
}

// SpaceChat is a space's chat, open: joined on the hub, hearing and saying. Safe for use from many goroutines.
type SpaceChat struct {
	hub   *Hub
	space Space
	room  string
	me    string

	events emitter[ChatEvent]
	off    func()

	mu       sync.Mutex
	name     string
	roster   *Roster
	messages []*Message // oldest first, by when written and then id
	byID     map[string]*Message
	present  map[string]Person
	closed   bool
	// Edits and deletions heard before the message they change: the hub hands over what it kept in its own order, and
	// one said live meanwhile can come first.
	pendingEdits   map[string]pendingEdit
	pendingDeletes map[string]string
	// The space's automod rules as signed; nil: none yet, so the default's.
	automod *SpaceAutomod
	// Rules signed rightly but by someone the roster held doesn't trust yet, taken once a newer roster makes their
	// signer the owner or an admin: each signer's newest, in the order received (a newer one goes to the back), at
	// most rulesSigners, so no one signer's can keep out another's.
	waiting []*SpaceAutomod
	// Messages the automod held or blocked, by id, until a moderator lets them through or takes them away. Never in
	// messages or byID.
	held map[string]*Message
	// Approvals heard, by message id (at most approvalSigners, one per signer, its highest edit, in the order
	// received), and the ids in the order first heard: a message may come after its approval, and newcomers are handed
	// them.
	approvals     map[string][]*AutomodApproval
	approvalOrder []string
}

// ChatOption is a choice made in opening a chat, such as [WithRoster].
type ChatOption func(*chatOptions)

type chatOptions struct{ roster *Roster }

// WithRoster starts from a roster held from before (kept from a [RosterEvent], say), believed where it is signed for
// the space's owner: the hub keeps only a room's newest packets, so a roster said long ago may no longer be among them.
func WithRoster(r *Roster) ChatOption { return func(o *chatOptions) { o.roster = r } }

// OpenChat joins space's chat on hub, as name, and asks for what was missed.
func OpenChat(ctx context.Context, hub *Hub, space Space, name string, options ...ChatOption) (*SpaceChat, error) {
	var o chatOptions
	for _, opt := range options {
		opt(&o)
	}
	c := &SpaceChat{
		hub:     hub,
		space:   space,
		room:    space.ChatRoom(),
		me:      hub.ID(),
		name:    name,
		roster:  FirstRoster(space.Owner, space.Kind),
		byID:    map[string]*Message{},
		present: map[string]Person{},

		pendingEdits:   map[string]pendingEdit{},
		pendingDeletes: map[string]string{},
		held:           map[string]*Message{},
		approvals:      map[string][]*AutomodApproval{},
	}
	if r := o.roster; r != nil && r.Version > c.roster.Version && r.TrustedFor(space.Owner) {
		c.roster = r.Clone()
	}
	// Listen before joining: the room's kept packets come right after the join's answer.
	c.off = hub.On(c.hubSaid)
	if _, err := hub.Join(ctx, c.room, space.ChatToken(), nil); err != nil {
		c.off()
		return nil, err
	}
	c.greet("", true)
	c.askSync()
	return c, nil
}

// Hub answers the hub the chat is on.
func (c *SpaceChat) Hub() *Hub { return c.hub }

// Space answers the space.
func (c *SpaceChat) Space() Space { return c.space }

// Room answers the chat's room on the hub.
func (c *SpaceChat) Room() string { return c.room }

// On calls fn with everything that happens from now on, on the goroutine that hears it: fn must not block. Answers
// the function that stops it.
func (c *SpaceChat) On(fn func(ChatEvent)) (off func()) { return c.events.on(fn) }

// Expect starts listening now for the first event pick takes, and answers the function that waits for it (or for
// ctx's end). Call it before doing what should make the event happen, then wait.
func (c *SpaceChat) Expect(pick func(ChatEvent) bool) func(ctx context.Context) (ChatEvent, error) {
	return expect(&c.events, func(e ChatEvent) (ChatEvent, bool, error) { return e, pick(e), nil })
}

// Messages answers the messages held, oldest first.
func (c *SpaceChat) Messages() []Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Message, len(c.messages))
	for i, m := range c.messages {
		out[i] = m.copy()
	}
	return out
}

// Message answers the message held with id.
func (c *SpaceChat) Message(id string) (Message, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.byID[id]; ok {
		return m.copy(), true
	}
	return Message{}, false
}

// People answers who has said they are here, by id.
func (c *SpaceChat) People() []Person {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Person, 0, len(c.present))
	for _, p := range c.present {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Roster answers the roster believed now.
func (c *SpaceChat) Roster() *Roster {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.roster.Clone()
}

// --- the automod (../automod/README.md) ----------------------------------------------------------------------------

// Automod answers the space's automod rules: as its owner or an admin set them, else [AutomodDefault].
func (c *SpaceChat) Automod() AutomodRules {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rules().clone()
}

// Held answers the messages the automod held or blocked, oldest first, with why: for a moderator to let through
// ([SpaceChat.Approve]) or take away ([SpaceChat.Delete]).
func (c *SpaceChat) Held() []HeldMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	held := c.heldInOrder()
	out := make([]HeldMessage, len(held))
	for i, m := range held {
		out[i] = HeldMessage{m.copy(), m.Automod.clone()}
	}
	return out
}

// MayReview answers whether this install may review what the automod holds: the owner, and whoever may manage
// messages.
func (c *SpaceChat) MayReview() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exempt(c.me)
}

// SetAutomod sets the space's automod rules for everyone in it, signed. Only the owner and admins can.
func (c *SpaceChat) SetAutomod(rules AutomodRules) error {
	c.mu.Lock()
	if !c.roster.CanManage(c.me) {
		c.mu.Unlock()
		return ErrNotAllowed("only the owner and admins set the automod")
	}
	version := int64(1)
	if c.automod != nil {
		version = c.automod.Version + 1
	}
	c.mu.Unlock()
	next := SignSpaceAutomod(c.room, rules, version, c.hub.Keys())
	if err := c.say(Obj{{"t", "automod"}, {"a", next.JSON()}}, true, ""); err != nil {
		return err
	}
	var out []ChatEvent
	c.mu.Lock()
	if c.newerAutomod(next) {
		out = c.takeAutomod(next)
	}
	c.mu.Unlock()
	c.emit(out)
	return nil
}

// Approve lets a held or blocked message through, for everyone: the owner, or one who manages messages above its
// writer, can.
func (c *SpaceChat) Approve(id string) error {
	c.mu.Lock()
	m, ok := c.held[id]
	if !ok {
		c.mu.Unlock()
		return ErrNoSuchMessage
	}
	edited, from := m.Edited, m.From
	may := (&AutomodApproval{By: c.me}).CountsFor(from, c.roster)
	c.mu.Unlock()
	if !may {
		return ErrNotAllowed("you can't let their messages through")
	}
	a := SignAutomodApproval(c.room, id, edited, c.hub.Keys())
	if err := c.say(Obj{{"t", "amok"}, {"a", a.JSON()}}, true, ""); err != nil {
		return err
	}
	c.mu.Lock()
	out := c.takeApproval(a)
	c.mu.Unlock()
	c.emit(out)
	return nil
}

// rules answers the rules in force. Holds c.mu; the slices are shared, to read only.
func (c *SpaceChat) rules() AutomodRules {
	if c.automod != nil {
		return c.automod.Rules
	}
	return AutomodDefault()
}

// exempt says whose messages the automod doesn't look at: the owner's, and those of whoever may manage messages.
// Holds c.mu.
func (c *SpaceChat) exempt(id string) bool {
	return c.roster.IsOwner(id) || c.roster.Can(id, PermManageMessages)
}

// shownName answers name as others are shown it: a stand-in where the automod finds it unfit. Holds c.mu.
func (c *SpaceChat) shownName(id, name string) string {
	if id == c.me || c.exempt(id) || AutomodCheckName(name, c.rules()).OK {
		return name
	}
	return AutomodStandIn(id)
}

// verdict answers why m is held or blocked; nil where it is shown (its writer's own, a moderator's, let through as it
// stands, or fine). Holds c.mu.
func (c *SpaceChat) verdict(m *Message) *AutomodVerdict {
	if m.From == c.me || c.exempt(m.From) {
		return nil
	}
	for _, a := range c.approvals[m.ID] {
		if a.Edited >= m.Edited && a.CountsFor(m.From, c.roster) {
			return nil
		}
	}
	v := AutomodCheck(AutomodText(*m), c.rules())
	if v.Action == AutomodAllow {
		return nil
	}
	return &v
}

// consider takes in a message heard (or handed on): shown, or held for review. Holds c.mu.
func (c *SpaceChat) consider(m *Message) []ChatEvent {
	if h, ok := c.held[m.ID]; ok {
		// Held already, and come again edited later by its writer: its words taken, and looked at again.
		if m.Edited > h.Edited && h.Editable() && h.From == m.From {
			h.setText(m.Text, m.Edited)
			return c.heldChanged(h, m.From)
		}
		return nil
	}
	if shown, ok := c.byID[m.ID]; ok {
		if len(c.take(m)) == 0 {
			return nil
		}
		return c.shownChanged(shown)
	}
	if !c.settle(m) {
		return nil
	}
	m.Name = c.shownName(m.From, m.Name)
	if v := c.verdict(m); v != nil {
		m.Automod = v
		c.held[m.ID] = m
		return []ChatEvent{HeldEvent{m.copy(), v.clone()}}
	}
	return c.add(m)
}

// shownChanged looks again at a shown message its writer just edited: taken out of sight where the automod now holds
// it, until a moderator lets it through. Holds c.mu.
func (c *SpaceChat) shownChanged(m *Message) []ChatEvent {
	v := c.verdict(m)
	if v == nil {
		return []ChatEvent{EditedEvent{m.ID, m.Text}}
	}
	c.drop(m.ID)
	m.Automod = v
	c.held[m.ID] = m
	return []ChatEvent{DeletedEvent{m.ID}, HeldEvent{m.copy(), v.clone()}}
}

// heldChanged looks again at a held message whose words, or whose rules, just changed: let through by `by` where it
// is fine now. Holds c.mu.
func (c *SpaceChat) heldChanged(m *Message, by string) []ChatEvent {
	v := c.verdict(m)
	if v == nil {
		return c.release(m.ID, by)
	}
	m.Automod = v
	return nil
}

// release shows a held message, let through by by. Holds c.mu.
func (c *SpaceChat) release(id, by string) []ChatEvent {
	m, ok := c.held[id]
	if !ok {
		return nil
	}
	delete(c.held, id)
	m.Automod = nil
	return append([]ChatEvent{ReleasedEvent{id, by}}, c.add(m)...)
}

// heldInOrder answers the held messages, oldest first. Holds c.mu.
func (c *SpaceChat) heldInOrder() []*Message {
	out := make([]*Message, 0, len(c.held))
	for _, m := range c.held {
		out = append(out, m)
	}
	slices.SortFunc(out, order)
	return out
}

// wantsApproval says whether a is news: none held from its signer for its message, or one for an older edit. Holds
// c.mu.
func (c *SpaceChat) wantsApproval(a *AutomodApproval) bool {
	for _, had := range c.approvals[a.ID] {
		if had.By == a.By {
			return a.Edited > had.Edited
		}
	}
	return true
}

// takeApproval keeps a, and lets its message through where it is held and a counts for it. Holds c.mu.
func (c *SpaceChat) takeApproval(a *AutomodApproval) []ChatEvent {
	if !c.wantsApproval(a) {
		return nil
	}
	// For a message held here, only one that counts for its writer: no one else's keeps a moderator's out.
	m, known := c.byID[a.ID]
	if !known {
		m, known = c.held[a.ID]
	}
	if known && !a.CountsFor(m.From, c.roster) {
		return nil
	}
	list, had := c.approvals[a.ID]
	if !had {
		c.approvalOrder = append(c.approvalOrder, a.ID)
	}
	// One per signer, its newest at the back; the first received goes past approvalSigners.
	list = slices.DeleteFunc(slices.Clone(list), func(x *AutomodApproval) bool { return x.By == a.By })
	list = append(list, a)
	if len(list) > approvalSigners {
		list = slices.Clone(list[len(list)-approvalSigners:])
	}
	c.approvals[a.ID] = list
	for len(c.approvalOrder) > Keep {
		delete(c.approvals, c.approvalOrder[0])
		c.approvalOrder = c.approvalOrder[1:]
	}
	if m, ok := c.held[a.ID]; ok && c.verdict(m) == nil {
		return c.release(a.ID, a.By)
	}
	// This install's own, held as it went: no longer marked once an approval that counts covers it, and told so.
	if own, ok := c.byID[a.ID]; ok && own.From == c.me && own.Automod != nil && a.Edited >= own.Edited && a.CountsFor(own.From, c.roster) {
		own.Automod = nil
		return []ChatEvent{ReleasedEvent{a.ID, a.By}}
	}
	return nil
}

// newerAutomod says whether a replaces the rules held. Holds c.mu.
func (c *SpaceChat) newerAutomod(a *SpaceAutomod) bool { return automodNewer(a, c.automod) }

// automodNewer says whether a replaces than (nil: none): a newer version, or at the same version (two admins at once)
// the signature that sorts last, on every device alike.
func automodNewer(a, than *SpaceAutomod) bool {
	return than == nil || a.Version > than.Version || (a.Version == than.Version && a.Sig > than.Sig)
}

// heardAutomod takes rules said in the room: believed where the roster held trusts their signer, kept waiting where
// they are signed rightly by someone it doesn't trust yet. Holds c.mu.
func (c *SpaceChat) heardAutomod(a *SpaceAutomod) []ChatEvent {
	if !c.newerAutomod(a) {
		return nil
	}
	if c.roster.CanManage(a.By) {
		if a.SignedIn(c.room) {
			return c.takeAutomod(a)
		}
		return nil
	}
	i := slices.IndexFunc(c.waiting, func(w *SpaceAutomod) bool { return w.By == a.By })
	if (i >= 0 && !automodNewer(a, c.waiting[i])) || !a.SignedIn(c.room) {
		return nil
	}
	if i >= 0 {
		c.waiting = slices.Delete(c.waiting, i, i+1)
	}
	c.waiting = append(c.waiting, a.clone())
	if len(c.waiting) > rulesSigners {
		c.waiting = slices.Clone(c.waiting[len(c.waiting)-rulesSigners:])
	}
	return nil
}

// rosterTaken takes the newest of the rules waiting whose signer the roster just taken trusts, where it is newer than
// the rules held. Holds c.mu.
func (c *SpaceChat) rosterTaken() []ChatEvent {
	var best *SpaceAutomod
	for _, w := range c.waiting {
		if c.roster.CanManage(w.By) && automodNewer(w, best) {
			best = w
		}
	}
	if best == nil || !c.newerAutomod(best) {
		return nil
	}
	return c.takeAutomod(best) // its signature checked when it was kept; takeAutomod drops what it overtakes
}

// takeAutomod believes a, and shows what the new rules let through. Holds c.mu.
func (c *SpaceChat) takeAutomod(a *SpaceAutomod) []ChatEvent {
	c.automod = a.clone()
	c.waiting = slices.DeleteFunc(c.waiting, func(w *SpaceAutomod) bool { return !c.newerAutomod(w) })
	out := []ChatEvent{AutomodEvent{a.Rules.clone()}}
	for _, m := range c.heldInOrder() {
		out = append(out, c.heldChanged(m, a.By)...)
	}
	return out
}

func (c *SpaceChat) emit(es []ChatEvent) {
	for _, e := range es {
		c.events.emit(e)
	}
}

func (c *SpaceChat) hubSaid(e HubEvent) {
	switch e := e.(type) {
	case RoomPacketEvent:
		if e.Room == c.room {
			c.heard(e.From, e.Payload)
		}
	case RoomWentEvent:
		if e.Room == c.room {
			c.mu.Lock()
			delete(c.present, e.ID)
			c.mu.Unlock()
			c.events.emit(LeftEvent{e.ID})
		}
	case RoomCameEvent:
		// A newcomer is told who is here: once, to them alone.
		if e.Room == c.room {
			c.greet(e.ID, false)
		}
	case ClosedEvent:
		c.off()
		c.events.emit(e)
	}
}

// take takes m in where it belongs, and answers what that changed. A message held already that comes again edited
// later, by its writer, has its words taken; one deleted or edited before it came has that done. Holds c.mu.
func (c *SpaceChat) take(m *Message) []ChatEvent {
	if held, ok := c.byID[m.ID]; ok {
		if m.Edited > held.Edited && held.Editable() && held.From == m.From {
			held.setText(m.Text, m.Edited)
			return []ChatEvent{EditedEvent{held.ID, held.Text}}
		}
		return nil
	}
	if !c.settle(m) {
		return nil
	}
	return c.add(m)
}

// settle does to m, new here, what was heard for it before it came: false where it was deleted. Holds c.mu.
func (c *SpaceChat) settle(m *Message) bool {
	if by, ok := c.pendingDeletes[m.ID]; ok && mayDelete(c.roster, by, m) {
		delete(c.pendingDeletes, m.ID)
		return false
	}
	if e, ok := c.pendingEdits[m.ID]; ok {
		delete(c.pendingEdits, m.ID)
		if m.Editable() && m.From == e.from && e.at > m.Edited {
			m.setText(e.text, e.at)
		}
	}
	return true
}

// add shows m, new here, where it belongs. Holds c.mu.
func (c *SpaceChat) add(m *Message) []ChatEvent {
	if _, ok := c.byID[m.ID]; ok {
		return nil
	}
	c.byID[m.ID] = m
	// Mostly at the end: find the place from the back.
	i := len(c.messages)
	for i > 0 && before(m, c.messages[i-1]) {
		i--
	}
	c.messages = slices.Insert(c.messages, i, m)
	for len(c.messages) > Keep {
		delete(c.byID, c.messages[0].ID)
		c.messages = c.messages[1:]
	}
	return []ChatEvent{MessageEvent{m.copy()}}
}

// drop takes away the message with id, shown or held by the automod; false where neither. Holds c.mu.
func (c *SpaceChat) drop(id string) bool {
	if _, ok := c.held[id]; ok {
		delete(c.held, id)
		return true
	}
	m, ok := c.byID[id]
	if !ok {
		return false
	}
	delete(c.byID, id)
	if i := slices.Index(c.messages, m); i >= 0 {
		c.messages = slices.Delete(c.messages, i, i+1)
	}
	return true
}

// say seals what and says it in the room: kept for later comers, or to one alone.
func (c *SpaceChat) say(what Obj, keep bool, to string) error {
	sealed := Seal(c.space.Key(), JSON(what))
	if to != "" && !keep {
		return c.hub.SendRoomTo(c.room, to, sealed)
	}
	return c.hub.SendRoom(c.room, sealed, keep)
}

// Name is the name this install writes under.
func (c *SpaceChat) Name() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.name
}

// Rename writes under name from now on, and tells everyone here.
func (c *SpaceChat) Rename(name string) {
	c.mu.Lock()
	c.name = strings.TrimSpace(name)
	c.mu.Unlock()
	c.greet("", false)
}

func (c *SpaceChat) greet(to string, ask bool) {
	c.mu.Lock()
	hi := Obj{{"t", "hi"}, {"n", c.name}, {"a", false}}
	c.mu.Unlock()
	if ask {
		hi = append(hi, Field{"q", true})
	}
	_ = c.say(hi, false, to) // closed: nobody to greet
}

func (c *SpaceChat) askSync() {
	c.mu.Lock()
	var since uint64
	if n := len(c.messages); n > 0 {
		since = c.messages[n-1].At
	}
	v := c.roster.Version
	var amv int64
	if c.automod != nil {
		amv = c.automod.Version
	}
	c.mu.Unlock()
	_ = c.say(Obj{{"t", "sync?"}, {"since", since}, {"v", v}, {"av", 0}, {"pv", 0}, {"amv", amv}}, false, "")
}

// SendOptions says where a message goes: as a reply, or in a thread.
type SendOptions struct {
	// ReplyTo is the id of the message it replies to.
	ReplyTo string
	// Thread is the id of the message whose thread it goes in.
	Thread string
	// Embeds are cards under the words ([Embed]); with them the words may be empty. A card a reader would leave off
	// is refused, as is a message too big for one of the hub's packets.
	Embeds []Embed
}

// Send writes text in the chat. Answers the message as sent.
func (c *SpaceChat) Send(text string) (Message, error) { return c.SendWith(text, SendOptions{}) }

// SendWith writes text as a reply, or in a thread. Answers the message as sent.
func (c *SpaceChat) SendWith(text string, o SendOptions) (Message, error) {
	t := strings.TrimSpace(text)
	if t == "" && len(o.Embeds) == 0 {
		return Message{}, ErrNothingToSend
	}
	if len(o.Embeds) > EmbedsMost {
		return Message{}, fmt.Errorf("a message has %d embeds at most", EmbedsMost)
	}
	var embeds []Embed
	for _, e := range o.Embeds {
		if err := e.Check(); err != nil {
			return Message{}, err
		}
		// As every reader will read it: trimmed and cut.
		read, _ := ParseJSON(JSON(e.JSON()))
		if e, ok := EmbedFromJSON(read); ok {
			embeds = append(embeds, e)
		}
	}
	c.mu.Lock()
	may, comments, name := c.roster.Can(c.me, PermToWrite(o.Thread != "")), c.roster.Can(c.me, PermComment), c.name
	exempt, rules := c.exempt(c.me), c.rules().clone()
	c.mu.Unlock()
	if !may {
		if comments {
			return Message{}, ErrNotAllowed("this space's roles let you comment, not post")
		}
		return Message{}, ErrNotAllowed("this space's roles don't let you write")
	}
	// What the automod would block isn't sent at all; what it would hold goes, and waits for a moderator.
	var verdict *AutomodVerdict
	if !exempt {
		v := AutomodCheck(AutomodText(Message{Text: t, Embeds: embeds}), rules)
		switch v.Action {
		case AutomodBlock:
			return Message{}, &AutomodBlockedError{v}
		case AutomodHold:
			verdict = &v
		}
	}
	m := &Message{ID: hex.EncodeToString(RandomBytes(8)), From: c.me, Name: name, Text: firstRunes(t, 4000),
		At: nowMs(), ReplyTo: o.ReplyTo, Thread: o.Thread, Embeds: embeds, Automod: verdict}
	m.Raw = m.JSON()
	if len(JSON(m.Raw)) > MessageMost {
		return Message{}, fmt.Errorf("too big: a message is %d bytes at most", MessageMost)
	}
	said := append(Obj{{"t", "msg"}}, m.JSON()...)
	if err := c.say(said, true, ""); err != nil {
		return Message{}, err
	}
	c.mu.Lock()
	c.take(m)
	out := m.copy()
	c.mu.Unlock()
	return out, nil
}

// Edit edits one of this install's own messages. Words the automod would block are refused, as in sending
// ([AutomodBlockedError]); words it would hold are said, and the message marked held.
func (c *SpaceChat) Edit(id, text string) error {
	t := strings.TrimSpace(text)
	c.mu.Lock()
	m, ok := c.byID[id]
	if !ok {
		c.mu.Unlock()
		return ErrNoSuchMessage
	}
	if m.From != c.me {
		c.mu.Unlock()
		return ErrNotAllowed("only its writer edits a message")
	}
	if !m.Editable() {
		c.mu.Unlock()
		return ErrNotAllowed("only words are edited, not a poll, a sticker or a voice message")
	}
	if t == "" {
		c.mu.Unlock()
		return ErrNothingToSend
	}
	// As in sending: what the automod would block isn't said; what it would hold is marked held.
	var verdict *AutomodVerdict
	if !c.exempt(c.me) {
		v := AutomodCheck(AutomodText(Message{Text: t, Embeds: m.Embeds}), c.rules())
		switch v.Action {
		case AutomodBlock:
			c.mu.Unlock()
			return &AutomodBlockedError{v}
		case AutomodHold:
			verdict = &v
		}
	}
	at := max(nowMs(), m.Edited+1)
	m.setText(t, at)
	m.Automod = verdict
	c.mu.Unlock()
	return c.say(Obj{{"t", "edit"}, {"id", id}, {"x", t}, {"ed", at}}, true, "")
}

// Delete takes a message away, shown or held by the automod: one's own, or anyone's below one with the right to
// manage messages.
func (c *SpaceChat) Delete(id string) error {
	c.mu.Lock()
	m, ok := c.byID[id]
	if !ok {
		m, ok = c.held[id]
	}
	if ok {
		if !mayDelete(c.roster, c.me, m) {
			c.mu.Unlock()
			return ErrNotAllowed("you can't delete that message")
		}
	}
	c.mu.Unlock()
	if err := c.say(Obj{{"t", "del"}, {"id", id}}, true, ""); err != nil {
		return err
	}
	c.mu.Lock()
	dropped := c.drop(id)
	c.mu.Unlock()
	if dropped {
		c.events.emit(DeletedEvent{id})
	}
	return nil
}

// Typing says this install is typing, or stopped.
func (c *SpaceChat) Typing(on bool) error {
	return c.say(Obj{{"t", "typing"}, {"on", on}}, false, "")
}

// UpdateRoster signs and says a new roster, made by change from the one held. Only the owner and admins can.
func (c *SpaceChat) UpdateRoster(change func(r *Roster)) (*Roster, error) {
	c.mu.Lock()
	if !c.roster.CanManage(c.me) {
		c.mu.Unlock()
		return nil, ErrNotAllowed("only the owner and admins change the roles")
	}
	n := c.roster.Next()
	c.mu.Unlock()
	change(n)
	signed := n.SignedBy(c.hub.Keys())
	if !signed.TrustedFor(c.space.Owner) {
		return nil, ErrNotAllowed("that roster would not be believed")
	}
	if err := c.say(Obj{{"t", "roster"}, {"r", signed.JSON()}}, true, ""); err != nil {
		return nil, err
	}
	c.emit(c.takeRoster(signed))
	return signed.Clone(), nil
}

// takeRoster believes r where it is newer than the one held, and answers what that changed.
func (c *SpaceChat) takeRoster(r *Roster) []ChatEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Version <= c.roster.Version {
		return nil
	}
	c.roster = r
	return append([]ChatEvent{RosterEvent{r.Clone()}}, c.rosterTaken()...)
}

func (c *SpaceChat) check(p Perm, id, what string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.roster.Can(c.me, p) || !c.roster.Outranks(c.me, id) {
		return ErrNotAllowed("you can't " + what + " them")
	}
	return nil
}

// Ban bans id for good and puts them out now.
func (c *SpaceChat) Ban(id string) error {
	if err := c.check(PermBan, id, "ban"); err != nil {
		return err
	}
	if _, err := c.UpdateRoster(func(r *Roster) { r.Banned[id] = true }); err != nil {
		return err
	}
	return c.say(Obj{{"t", "kick"}, {"to", id}}, false, "")
}

// Unban lets id back in.
func (c *SpaceChat) Unban(id string) error {
	_, err := c.UpdateRoster(func(r *Roster) { delete(r.Banned, id) })
	return err
}

// Mute mutes id in the space's calls, for everyone (on false lifts it). Written in the roster, so only the owner and
// admins can.
func (c *SpaceChat) Mute(id string, on bool) error {
	if err := c.check(PermMuteOthers, id, "mute"); err != nil {
		return err
	}
	_, err := c.UpdateRoster(func(r *Roster) {
		if on {
			r.Muted[id] = true
		} else {
			delete(r.Muted, id)
		}
	})
	return err
}

// AnnounceRoster says the roster held again, kept, so the hub keeps it among the room's newest packets for whoever
// joins later. The hub keeps only so many (300 by default); in a busy space a keeper says it again now and then. It is
// the same signed roster, so nobody holding it changes anything. Does nothing where no one has signed one yet.
func (c *SpaceChat) AnnounceRoster() error {
	c.mu.Lock()
	r := c.roster.Clone()
	c.mu.Unlock()
	if r.Sig == "" {
		return nil
	}
	return c.say(Obj{{"t", "roster"}, {"r", r.JSON()}}, true, "")
}

// SetRole gives id a role ("moderator", "member", or one of the space's own). Admin is [SpaceChat.GrantAdmin].
func (c *SpaceChat) SetRole(id, role string) error {
	if role == RoleAdmin {
		return c.GrantAdmin(id)
	}
	_, err := c.UpdateRoster(func(r *Roster) {
		r.Assigned[id] = role
		delete(r.AdminGrants, id)
	})
	return err
}

// GrantAdmin names id an admin: only the owner can.
func (c *SpaceChat) GrantAdmin(id string) error {
	c.mu.Lock()
	owner := c.roster.IsOwner(c.me)
	c.mu.Unlock()
	if !owner {
		return ErrNotAllowed("only the owner names admins")
	}
	_, err := c.UpdateRoster(func(r *Roster) { r.GrantAdmin(c.hub.Keys(), id) })
	return err
}

// Remove puts id out now; they can come back.
func (c *SpaceChat) Remove(id string) error {
	if err := c.check(PermRemoveMembers, id, "remove"); err != nil {
		return err
	}
	return c.say(Obj{{"t", "kick"}, {"to", id}}, false, "")
}

// Close leaves the chat's room.
func (c *SpaceChat) Close() error {
	c.mu.Lock()
	was := c.closed
	c.closed = true
	c.mu.Unlock()
	c.off()
	if was || c.hub.Closed() {
		return nil
	}
	return c.hub.Leave(c.room)
}

// answers says whether this install answers asker's catching up: the lowest name of those here besides them. Holds
// c.mu.
func (c *SpaceChat) answers(asker string) bool {
	lowest := ""
	for id := range c.present {
		if id != asker && (lowest == "" || id < lowest) {
			lowest = id
		}
	}
	return lowest == "" || c.me <= lowest
}

func (c *SpaceChat) heard(from string, payload []byte) {
	clear := Open(c.space.Key(), payload)
	if clear == nil {
		return
	}
	v, err := ParseJSON(clear)
	if err != nil {
		return
	}
	m, ok := v.(Obj)
	if !ok {
		return
	}
	if to, ok := m.Str("to"); ok && to != c.me {
		return
	}
	t, _ := m.Str("t")

	var out []ChatEvent
	var replies []func()
	kicked := false

	c.mu.Lock()
	roster := c.roster
	if roster.Banned[from] {
		c.mu.Unlock()
		return
	}
	switch t {
	case "typing":
		if from != c.me {
			out = append(out, TypingEvent{from, m.Get("on") == true})
		}
	case "hi":
		if from == c.me {
			break
		}
		p := Person{ID: from}
		if n, ok := m.Str("n"); ok {
			p.Name = strings.TrimSpace(n)
		}
		p.Name = c.shownName(from, p.Name)
		p.Username, _ = m.Str("u")
		c.present[from] = p
		out = append(out, HelloEvent{p})
		if m.Get("q") == true {
			replies = append(replies, func() { c.greet(from, false) })
		}
	case "msg":
		if msg, ok := MessageFromJSON(m, from); ok && roster.Can(from, PermToWrite(msg.Thread != "")) {
			out = append(out, c.consider(&msg)...)
		}
	case "hist":
		list, _ := m.Get("m").([]any)
		for _, x := range list {
			j, ok := x.(Obj)
			if !ok {
				continue
			}
			f, ok := j.Str("f")
			if !ok {
				continue
			}
			// The writer a history names is held to the roster as a live message's is.
			if msg, ok := MessageFromJSON(j, f); ok && roster.Can(f, PermToWrite(msg.Thread != "")) {
				out = append(out, c.consider(&msg)...)
			}
		}
	case "edit":
		id, ok1 := m.Str("id")
		x, ok2 := m.Str("x")
		ed, ok3 := m.Count("ed")
		if !ok1 || !ok2 || !ok3 {
			break
		}
		// Only its writer's own word: an edit from anyone else is no edit.
		text := strings.TrimSpace(x)
		if h, ok := c.held[id]; ok {
			// Held, and changed: let through where it is fine now.
			if h.Editable() && h.From == from && ed > h.Edited {
				h.setText(text, ed)
				out = append(out, c.heldChanged(h, from)...)
			}
		} else if msg, ok := c.byID[id]; !ok {
			if len(c.pendingEdits) < pendingKept {
				c.pendingEdits[id] = pendingEdit{from, text, ed}
			}
		} else if msg.Editable() && msg.From == from && ed > msg.Edited {
			msg.setText(text, ed)
			out = append(out, c.shownChanged(msg)...)
		}
	case "del":
		id, ok := m.Str("id")
		if !ok {
			break
		}
		msg, ok := c.byID[id]
		if !ok {
			msg, ok = c.held[id]
		}
		if !ok {
			// Before the message it takes away: held for it.
			if len(c.pendingDeletes) < pendingKept {
				c.pendingDeletes[id] = from
			}
		} else if mayDelete(roster, from, msg) {
			c.drop(id)
			out = append(out, DeletedEvent{id})
		}
	case "roster":
		if r := RosterFromJSON(m.Get("r")); r != nil && r.Version > roster.Version && r.TrustedFor(c.space.Owner) {
			c.roster = r
			out = append(out, RosterEvent{r.Clone()})
			out = append(out, c.rosterTaken()...)
		}
	case "kick":
		if to, _ := m.Str("to"); to == c.me && roster.Can(from, PermRemoveMembers) && roster.Outranks(from, c.me) {
			out = append(out, RemovedEvent{roster.Banned[c.me]})
			kicked = true
		}
	case "sync?":
		if from != c.me {
			for _, p := range c.answerSync(from, m, roster) {
				replies = append(replies, func() { _ = c.say(p, false, from) })
			}
		}
	case "automod":
		// Signed by the owner or an admin, whoever passes it on.
		if a := SpaceAutomodFromJSON(m.Get("a")); a != nil {
			out = append(out, c.heardAutomod(a)...)
		}
	case "amok":
		if a := AutomodApprovalFromJSON(m.Get("a")); a != nil && a.By == from && c.wantsApproval(a) && a.SignedIn(c.room) {
			out = append(out, c.takeApproval(a)...)
		}
	case "amoks":
		// Approvals handed on with a history: each signed by its moderator, whoever passes it.
		list, _ := m.Get("a").([]any)
		if len(list) > answerMost {
			list = list[:answerMost]
		}
		for _, j := range list {
			if a := AutomodApprovalFromJSON(j); a != nil && c.wantsApproval(a) && a.SignedIn(c.room) {
				out = append(out, c.takeApproval(a)...)
			}
		}
	}
	c.mu.Unlock()

	for _, say := range replies {
		say()
	}
	c.emit(out)
	if kicked {
		_ = c.Close()
	}
}

// answerSync answers what asker missed, where this install is the one to (held messages too, then the approvals of
// what it hands on), and the automod's rules and the roster where theirs are older. Holds c.mu; answers what to say to
// asker alone once it is let go.
func (c *SpaceChat) answerSync(asker string, m Obj, roster *Roster) []Obj {
	var says []Obj
	if c.answers(asker) {
		since, _ := m.Count("since")
		fromAt, _ := m.Count("from")
		var have map[string]bool
		if list, ok := m.Get("have").([]any); ok {
			have = map[string]bool{}
			for _, x := range list {
				if s, ok := x.(string); ok {
					have[s] = true
				}
			}
		}
		known := c.messages
		if len(c.held) > 0 {
			known = slices.Clone(c.messages)
			for _, h := range c.held {
				known = append(known, h)
			}
			slices.SortFunc(known, order)
		}
		var all []*Message
		for _, x := range known {
			if have == nil {
				if x.At > since {
					all = append(all, x)
				}
			} else if (x.At >= fromAt || x.At > since) && !have[x.ID[:min(12, len(x.ID))]] {
				all = append(all, x)
			}
		}
		if len(all) > answerMost {
			all = all[len(all)-answerMost:]
		}
		// In lots that fit one packet of the relay's 64 KB.
		var lot []any
		size := 0
		flush := func() {
			says = append(says, Obj{{"t", "hist"}, {"to", asker}, {"m", lot}})
			lot, size = nil, 0
		}
		for _, x := range all {
			j := x.stored()
			n := len(JSON(j))
			if size+n > histLot && len(lot) > 0 {
				flush()
			}
			size += n
			lot = append(lot, j)
		}
		if len(lot) > 0 {
			flush()
		}
		// The approvals of what was handed on, after it: an older build has no case for amoks and passes over it.
		ids := make(map[string]bool, len(all))
		for _, x := range all {
			ids[x.ID] = true
		}
		var approvals []any
		for _, id := range c.approvalOrder {
			if ids[id] {
				for _, a := range c.approvals[id] {
					approvals = append(approvals, a.JSON())
				}
			}
		}
		for i := 0; i < len(approvals); i += approvalLot {
			says = append(says, Obj{{"t", "amoks"}, {"to", asker}, {"a", approvals[i:min(i+approvalLot, len(approvals))]}})
		}
	}
	if am := c.automod; am != nil {
		if amv, ok := m.Int("amv"); !ok || am.Version > amv {
			says = append(says, Obj{{"t", "automod"}, {"to", asker}, {"a", am.JSON()}})
		}
	}
	if roster.Sig != "" {
		v, ok := m.Int("v")
		if !ok || roster.Version > v {
			r := roster.JSON()
			says = append(says, Obj{{"t", "roster"}, {"to", asker}, {"r", r}})
		}
	}
	return says
}
