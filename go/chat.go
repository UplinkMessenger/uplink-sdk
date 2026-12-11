package uplink

// A space's chat (lib/voice/hangout.dart, HangoutRoom; core/src/chat.rs): its room on the hub, sealed with the
// space's key, where messages, edits, deletions, the roster and moderation are said. Each packet is JSON with its kind
// in "t".
//
// Who wrote what: a message, an edit, a deletion and a kick are signed by whoever says them (PROTOCOL.md, and
// [SignPacket] here), so neither the relay nor another member can say one in someone's name. What an app that doesn't
// sign yet writes is read as before: its writer is the one the hub says sent it.
//
// History: the hub keeps the newest kept packets of a room (a message, an edit, a deletion, the roster) for whoever
// joins later; coming in, a device also asks ("sync?") for what it missed, and the one there with the lowest name
// answers ("hist"), so one copy comes back, not one from each. A signed message in an answer is read by its own
// signature; an unsigned one only from an answerer who may manage the space.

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

// A history's entry for a signed message carries the message's own fields too, for readers that don't know signed
// packets, where it stays under this many bytes.
const bothMost = 24_000

// The most bytes in one entry of a history: with more it fits no packet, and the hub closes whoever sends it. A signed
// message full of quotes can grow past it, its packet being written as a string in the entry.
const entryMost = 64_000

// The most messages waiting for the post their thread hangs from.
const waitingMost = 1000

// PresentMost is the most people held as here.
const PresentMost = 1000

// How often one asker's catching up is answered: this many times in this long (a device coming back after a dropped
// connection asks again).
const (
	answersMost = 3
	answersIn   = 30 * time.Second
)

// ErrNothingToSend is Send's answer for words that are only spaces.
var ErrNothingToSend = errors.New("uplink: nothing to send")

// ErrNoSuchMessage is the answer for a message this chat doesn't hold.
var ErrNoSuchMessage = errors.New("uplink: no such message")

func signedMessage(room, kind string, fields []byte) []byte {
	return append([]byte("ghost-hangout signed v1|"+room+"|"+kind+"|"), fields...)
}

// SignPacket answers a packet of kind ("msg", "edit", "del", "kick") signed by keys for the chat room room: the text said
// in the room, {"t":"<kind>","sg":"<signature>", and then fields, with the signer's public key in "k", without its first
// brace. What is signed is "ghost-hangout signed v1|<room>|<kind>|" and those fields as JSON.
func SignPacket(keys *Keys, room, kind string, fields Obj) string {
	f := slices.DeleteFunc(slices.Clone(fields), func(f Field) bool { return f.Key == "t" || f.Key == "sg" })
	f.Set("k", keys.PublicHex())
	body := JSON(f)
	sig := hex.EncodeToString(keys.Sign(signedMessage(room, kind, body)))
	return `{"t":"` + kind + `","sg":"` + sig + `",` + string(body[1:])
}

// OpenSigned reads a signed packet's text (clear) of kind said in room: its fields and the name of whoever signed it;
// false where it is not exactly what [SignPacket] writes or its signature doesn't check out.
func OpenSigned(clear, kind, room string) (Obj, string, bool) {
	rest, ok := strings.CutPrefix(clear, `{"t":"`+kind+`","sg":"`)
	if !ok || len(rest) < 128 || !isHex(rest[:128], 128) {
		return nil, "", false
	}
	sig, _ := hex.DecodeString(rest[:128])
	if rest, ok = strings.CutPrefix(rest[128:], `",`); !ok {
		return nil, "", false
	}
	body := []byte("{" + rest)
	v, err := ParseJSON(body)
	if err != nil {
		return nil, "", false
	}
	o, ok := v.(Obj)
	if !ok || o.Has("t") || o.Has("sg") {
		return nil, "", false
	}
	k, _ := o.Str("k")
	if !isHex(k, 66) {
		return nil, "", false
	}
	key, _ := hex.DecodeString(k)
	if !Verify(key, signedMessage(room, kind, body), sig) {
		return nil, "", false
	}
	return o, IDOf(key), true
}

// Message is a message in a space's chat.
type Message struct {
	// ID is 16 hex digits, made by its writer.
	ID string
	// From is its writer's name on the hub: who signed it, or who the hub said where it is unsigned ([Message.Signed]).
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
	// Signed is whether its writer signed it: From is then the name of the key that signed, whatever the relay said.
	// Where false, From is only who the relay (or, in a history, a manager of the space) says wrote it.
	Signed bool
	// Packet is the signed packet it came in, to hand on in a history; "" where unsigned.
	Packet string
	// EditPacket is its latest signed edit's packet, handed on after it; "" where none.
	EditPacket string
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
	at, ok3 := timeIn(j, "at")
	if !ok1 || !ok2 || !ok3 || depthOf(j) > messageDepthMost {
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
	m := Message{ID: id, From: from, Text: firstRunes(text, WordsMost), At: at, Embeds: embeds, Raw: j}
	if n, ok := j.Str("n"); ok {
		m.Name = cutText(n, NameMost)
	}
	m.Edited, _ = timeIn(j, "ed")
	if rp, ok := j.Get("rp").(Obj); ok {
		m.ReplyTo, _ = rp.Str("id")
	}
	if th, ok := j.Str("th"); ok && th != "" && utf8.RuneCountInString(th) <= 64 && th != id {
		m.Thread = th
	}
	return m, true
}

// stored answers what a history says of it: a signed message by its packet (and its latest signed edit after it), with
// its own fields beside the packet where that stays small, for readers that don't know signed packets.
func (m *Message) stored() []Obj {
	j := slices.Clone(m.Raw)
	if j == nil {
		j = m.JSON()
	}
	j.Set("f", m.From)
	tooBig := func(j Obj) bool { return len(JSON(j)) > entryMost }
	if m.Packet == "" {
		return slices.DeleteFunc([]Obj{j}, tooBig)
	}
	j = slices.DeleteFunc(j, func(f Field) bool { return f.Key == "t" || f.Key == "sg" || f.Key == "k" })
	j.Set("p", m.Packet)
	if len(JSON(j)) > bothMost {
		j = Obj{{"f", m.From}, {"p", m.Packet}}
	}
	out := []Obj{j}
	if m.EditPacket != "" {
		out = append(out, Obj{{"f", m.From}, {"p", m.EditPacket}})
	}
	return slices.DeleteFunc(out, tooBig)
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
		if len(m.Embeds) > 0 {
			m.Raw.Set("x", EmbedFallback(text, m.Embeds))
		}
	} else {
		m.Raw.Set("x", text)
	}
	m.Raw.Set("ed", at)
}

// edit takes e, said by from, where it may change m: its writer's own word, signed where m is signed, and later than its
// last edit. Answers whether it did.
func (m *Message) edit(from string, signed bool, e pendingEdit) bool {
	if from != m.From || (m.Signed && !signed) || e.at <= m.Edited || !m.Editable() {
		return false
	}
	m.setText(e.text, e.at)
	m.EditPacket = e.packet
	return true
}

// mayDelete says whether by may take m away: its writer, the owner, or one above them with the right to manage
// messages; a signed message only by a signed word.
func mayDelete(r *Roster, by string, signed bool, m *Message) bool {
	return (signed || !m.Signed) &&
		(by == m.From || r.IsOwner(by) || (r.Can(by, PermManageMessages) && r.Outranks(by, m.From)))
}

func (m *Message) copy() Message {
	c := *m
	c.Raw = slices.Clone(m.Raw)
	c.Embeds = slices.Clone(m.Embeds)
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
)

func (MessageEvent) chatEvent() {}
func (EditedEvent) chatEvent()  {}
func (DeletedEvent) chatEvent() {}
func (HelloEvent) chatEvent()   {}
func (LeftEvent) chatEvent()    {}
func (TypingEvent) chatEvent()  {}
func (RosterEvent) chatEvent()  {}
func (RemovedEvent) chatEvent() {}
func (ClosedEvent) chatEvent()  {}

func before(a, b *Message) bool {
	if a.At != b.At {
		return a.At < b.At
	}
	return a.ID < b.ID
}

func nowMs() uint64 { return uint64(time.Now().UnixMilli()) }

// The most edits and deletions held for messages not here yet.
const pendingKept = 200

// pendingKey is whose word an edit or a deletion held is: each writer's is held apart, and what they signed apart from
// what only the hub says is theirs, so nobody's takes the place of another's.
type pendingKey struct {
	id, from string
	signed   bool
}

type pendingEdit struct {
	text   string
	at     uint64
	packet string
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
	pendingEdits   map[pendingKey]pendingEdit
	pendingDeletes map[pendingKey]bool
	// Messages in a thread whose post isn't held yet, by that post's id.
	waiting      map[string][]*Message
	waitingCount int
	// When each asker's catching up was last answered.
	answered map[string][]time.Time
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
	room := space.ChatRoom()
	first := FirstRosterIn(space.Owner, space.Kind, room)
	if space.Owner == "" {
		first = FirstRoster("", space.Kind)
	}
	c := newChat(space, room, hub.ID(), name, first)
	c.hub = hub
	if r := o.roster; r != nil && r.NewerThan(first) && r.TrustedIn(space.Owner, room) {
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

func newChat(space Space, room, me, name string, roster *Roster) *SpaceChat {
	return &SpaceChat{
		space:   space,
		room:    room,
		me:      me,
		name:    cutText(name, NameMost),
		roster:  roster,
		byID:    map[string]*Message{},
		present: map[string]Person{},

		pendingEdits:   map[pendingKey]pendingEdit{},
		pendingDeletes: map[pendingKey]bool{},
		waiting:        map[string][]*Message{},
		answered:       map[string][]time.Time{},
	}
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

// take takes m where the roster lets its writer write it, its thread's post held (or holds it for later where the post
// isn't here yet), and answers what that changed: itself, and the comments that were waiting for it. One held already
// stays as it is: only an edit changes a message. Holds c.mu.
func (c *SpaceChat) take(m *Message) []ChatEvent {
	if _, held := c.byID[m.ID]; held || m.At > nowMs()+aheadMost {
		return nil
	}
	if m.Thread == "" {
		if !c.roster.Can(m.From, PermChat) || !c.add(m) {
			return nil
		}
		out := []ChatEvent{MessageEvent{m.copy()}}
		lot := c.waiting[m.ID]
		delete(c.waiting, m.ID)
		c.waitingCount -= len(lot)
		for _, w := range lot {
			if _, held := c.byID[w.ID]; !held && c.roster.Can(w.From, PermComment) && c.add(w) {
				out = append(out, MessageEvent{w.copy()})
			}
		}
		return out
	}
	post, ok := c.byID[m.Thread]
	if !ok {
		lot := c.waiting[m.Thread]
		if c.waitingCount < waitingMost && !slices.ContainsFunc(lot, func(w *Message) bool { return w.ID == m.ID }) {
			c.waiting[m.Thread] = append(lot, m)
			c.waitingCount++
		}
		return nil
	}
	// A thread hangs from a post, not from a comment.
	if post.Thread != "" || !c.roster.Can(m.From, PermComment) || !c.add(m) {
		return nil
	}
	return []ChatEvent{MessageEvent{m.copy()}}
}

// add puts m in its place; false where it was deleted before it came. One edited before it came has that done. Holds
// c.mu.
func (c *SpaceChat) add(m *Message) bool {
	deleted := false
	for k := range c.pendingDeletes {
		if k.id == m.ID {
			deleted = deleted || mayDelete(c.roster, k.from, k.signed, m)
			delete(c.pendingDeletes, k)
		}
	}
	if deleted {
		return false
	}
	for _, signed := range []bool{true, false} {
		k := pendingKey{m.ID, m.From, signed}
		if e, ok := c.pendingEdits[k]; ok {
			delete(c.pendingEdits, k)
			m.edit(m.From, signed, e)
		}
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
	return true
}

// drop takes away the message with id; false where none was held. Holds c.mu.
func (c *SpaceChat) drop(id string) bool {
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
	return c.sayText(string(JSON(what)), keep, to)
}

// saySigned signs fields as a packet of kind and says it to everyone. Answers the packet's text, to hand on in a history.
func (c *SpaceChat) saySigned(kind string, fields Obj, keep bool) (string, error) {
	packet := SignPacket(c.hub.Keys(), c.room, kind, fields)
	return packet, c.sayText(packet, keep, "")
}

func (c *SpaceChat) sayText(text string, keep bool, to string) error {
	sealed, err := Seal(c.space.Key(), []byte(text))
	if err != nil {
		return err
	}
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
	c.name = cutText(name, NameMost)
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
	v, e := c.roster.Version, c.roster.Epoch
	c.mu.Unlock()
	_ = c.say(Obj{{"t", "sync?"}, {"since", since}, {"v", v}, {"e", e}, {"av", 0}, {"pv", 0}}, false, "")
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
		read, err := ParseJSON(JSON(e.JSON()))
		if err != nil {
			return Message{}, fmt.Errorf("an embed no reader would read: %w", err)
		}
		if e, ok := EmbedFromJSON(read); ok {
			embeds = append(embeds, e)
		}
	}
	c.mu.Lock()
	if post, ok := c.byID[o.Thread]; ok && post.Thread != "" {
		c.mu.Unlock()
		return Message{}, errors.New("a thread hangs from a post, not from a comment")
	}
	may, comments, name := c.roster.Can(c.me, PermToWrite(o.Thread != "")), c.roster.Can(c.me, PermComment), c.name
	c.mu.Unlock()
	if !may {
		if comments {
			return Message{}, ErrNotAllowed("this space's roles let you comment, not post")
		}
		return Message{}, ErrNotAllowed("this space's roles don't let you write")
	}
	m := &Message{ID: hex.EncodeToString(RandomBytes(8)), From: c.me, Name: name, Text: firstRunes(t, WordsMost),
		At: nowMs(), ReplyTo: o.ReplyTo, Thread: o.Thread, Embeds: embeds, Signed: true}
	fields := m.JSON()
	if len(JSON(fields)) > MessageMost {
		return Message{}, fmt.Errorf("too big: a message is %d bytes at most", MessageMost)
	}
	if depthOf(fields) > messageDepthMost {
		return Message{}, fmt.Errorf("too deep: a message nests %d objects and lists at most", messageDepthMost)
	}
	packet, err := c.saySigned("msg", fields, true)
	if err != nil {
		return Message{}, err
	}
	m.Raw, m.Packet = fields, packet
	c.mu.Lock()
	c.take(m)
	out := m.copy()
	c.mu.Unlock()
	return out, nil
}

// Edit edits one of this install's own messages.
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
	// Later than the last edit, or no reader would take it. Said before c.mu is let go, so that two edits at once are
	// said in the order of their times.
	defer c.mu.Unlock()
	e := pendingEdit{text: firstRunes(t, WordsMost), at: max(nowMs(), m.Edited+1)}
	var err error
	if e.packet, err = c.saySigned("edit", Obj{{"id", id}, {"x", e.text}, {"ed", e.at}}, true); err != nil {
		return err
	}
	m.edit(c.me, true, e)
	return nil
}

// Delete takes a message away: one's own, or anyone's below one with the right to manage messages.
func (c *SpaceChat) Delete(id string) error {
	c.mu.Lock()
	if m, ok := c.byID[id]; ok {
		if !mayDelete(c.roster, c.me, true, m) {
			c.mu.Unlock()
			return ErrNotAllowed("you can't delete that message")
		}
	}
	c.mu.Unlock()
	if _, err := c.saySigned("del", Obj{{"id", id}}, true); err != nil {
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

// UpdateRoster signs and says a new roster, made by change from the one held. Only the owner and admins can; the owner's
// always replaces whatever an admin signed before it (it starts a new epoch: [Roster.NextBy]).
func (c *SpaceChat) UpdateRoster(change func(r *Roster)) (*Roster, error) {
	c.mu.Lock()
	if !c.roster.CanManage(c.me) {
		c.mu.Unlock()
		return nil, ErrNotAllowed("only the owner and admins change the roles")
	}
	held := c.roster
	c.mu.Unlock()
	n, err := held.NextBy(c.me)
	if err != nil {
		return nil, err
	}
	epoch, version := n.Epoch, n.Version
	change(n)
	n.Epoch, n.Version = epoch, version
	signed := n.SignedBy(c.hub.Keys())
	if !signed.TrustedIn(c.space.Owner, c.room) || !signed.NewerThan(held) {
		return nil, ErrNotAllowed("that roster would not be believed")
	}
	if err := c.say(Obj{{"t", "roster"}, {"r", signed.JSON()}}, true, ""); err != nil {
		return nil, err
	}
	if c.takeRoster(signed) {
		c.events.emit(RosterEvent{signed.Clone()})
	}
	return signed.Clone(), nil
}

// takeRoster believes r where it is newer than the one held.
func (c *SpaceChat) takeRoster(r *Roster) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !r.NewerThan(c.roster) {
		return false
	}
	c.roster = r
	return true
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
	_, err := c.saySigned("kick", Obj{{"to", id}}, false)
	return err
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
	_, err := c.saySigned("kick", Obj{{"to", id}}, false)
	return err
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

// mayAnswer says whether asker's catching up may be answered now: answersMost times in answersIn. Holds c.mu.
func (c *SpaceChat) mayAnswer(asker string) bool {
	now := time.Now()
	old := func(t time.Time) bool { return now.Sub(t) >= answersIn }
	if _, ok := c.answered[asker]; !ok && len(c.answered) >= PresentMost {
		for id, times := range c.answered {
			if !slices.ContainsFunc(times, func(t time.Time) bool { return !old(t) }) {
				delete(c.answered, id)
			}
		}
		if len(c.answered) >= PresentMost {
			return false
		}
	}
	times := slices.DeleteFunc(c.answered[asker], old)
	may := len(times) < answersMost
	if may {
		times = append(times, now)
	}
	c.answered[asker] = times
	return may
}

// heardOutcome is what came of a packet: what to tell, what to say, and whether this install was put out. Done once c.mu
// is let go.
type heardOutcome struct {
	events  []ChatEvent
	replies []func()
	kicked  bool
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

	var out heardOutcome
	c.mu.Lock()
	if !c.roster.Banned[from] {
		c.read(m, string(clear), from, &out)
	}
	c.mu.Unlock()

	for _, say := range out.replies {
		say()
	}
	c.emit(out.events)
	if out.kicked {
		_ = c.Close()
	}
}

// read reads one packet (m, whose text is clear) that sender sent: where it is signed, its writer is who signed it and
// its fields are the signed ones; where not, its writer is the sender. Holds c.mu.
func (c *SpaceChat) read(m Obj, clear, sender string, out *heardOutcome) {
	t, _ := m.Str("t")
	writer, signed, packet := sender, false, ""
	if m.Has("sg") {
		fields, id, ok := OpenSigned(clear, t, c.room)
		// Someone banned isn't heard through someone else either.
		if !ok || c.roster.Banned[id] {
			return
		}
		m, writer, signed, packet = fields, id, true, clear
	}
	roster := c.roster
	switch t {
	case "typing":
		if writer != c.me {
			out.events = append(out.events, TypingEvent{writer, m.Get("on") == true})
		}
	case "hi":
		if writer == c.me {
			break
		}
		if _, ok := c.present[writer]; !ok && len(c.present) >= PresentMost {
			break
		}
		p := Person{ID: writer}
		if n, ok := m.Str("n"); ok {
			p.Name = cutText(n, NameMost)
		}
		if u, ok := m.Str("u"); ok {
			p.Username = cutText(u, NameMost)
		}
		c.present[writer] = p
		out.events = append(out.events, HelloEvent{p})
		if m.Get("q") == true {
			out.replies = append(out.replies, func() { c.greet(writer, false) })
		}
	case "msg":
		if msg, ok := MessageFromJSON(m, writer); ok {
			msg.Signed, msg.Packet = signed, packet
			out.events = append(out.events, c.take(&msg)...)
		}
	case "hist":
		fromManager := roster.CanManage(sender)
		list, _ := m.Get("m").([]any)
		for _, x := range list {
			j, ok := x.(Obj)
			if !ok {
				continue
			}
			if p, ok := j.Str("p"); ok {
				// Signed: read as it would be said live, by its own signature.
				v, err := ParseJSON([]byte(p))
				if err != nil {
					continue
				}
				inner, _ := v.(Obj)
				if t, _ := inner.Str("t"); inner.Has("sg") && (t == "msg" || t == "edit") {
					c.read(inner, p, sender, out)
				}
				continue
			}
			// Unsigned: the writer it names is only the answerer's word, taken from who may manage the space, and held to
			// the roster as a live message's is.
			f, ok := j.Str("f")
			if !ok || !fromManager {
				continue
			}
			if msg, ok := MessageFromJSON(j, f); ok {
				out.events = append(out.events, c.take(&msg)...)
			}
		}
	case "edit":
		id, ok1 := m.Str("id")
		x, ok2 := m.Str("x")
		ed, ok3 := timeIn(m, "ed")
		if !ok1 || !ok2 || !ok3 || ed > nowMs()+aheadMost {
			break
		}
		// Only its writer's own word: an edit from anyone else is no edit.
		e := pendingEdit{cutText(x, WordsMost), ed, packet}
		if msg, ok := c.byID[id]; !ok {
			k := pendingKey{id, writer, signed}
			if held, ok := c.pendingEdits[k]; (ok && e.at > held.at) || (!ok && len(c.pendingEdits) < pendingKept) {
				c.pendingEdits[k] = e
			}
		} else if msg.edit(writer, signed, e) {
			out.events = append(out.events, EditedEvent{id, e.text})
		}
	case "del":
		id, ok := m.Str("id")
		if !ok {
			break
		}
		if msg, ok := c.byID[id]; !ok {
			// Before the message it takes away: held for it.
			if len(c.pendingDeletes) < pendingKept {
				c.pendingDeletes[pendingKey{id, writer, signed}] = true
			}
		} else if mayDelete(roster, writer, signed, msg) {
			c.drop(id)
			out.events = append(out.events, DeletedEvent{id})
		}
	case "roster":
		if r := RosterFromJSON(m.Get("r")); r != nil && r.NewerThan(roster) && r.TrustedIn(c.space.Owner, c.room) {
			c.roster = r
			out.events = append(out.events, RosterEvent{r.Clone()})
		}
	case "kick":
		if to, _ := m.Str("to"); to == c.me && roster.Can(writer, PermRemoveMembers) && roster.Outranks(writer, c.me) {
			out.events = append(out.events, RemovedEvent{roster.Banned[c.me]})
			out.kicked = true
		}
	case "sync?":
		if writer != c.me && c.mayAnswer(writer) {
			out.replies = append(out.replies, c.answerSync(writer, m, roster)...)
		}
	}
}

// answerSync answers what asker missed, where this install is the one to, and the roster where theirs is older. Holds
// c.mu; answers what to say once it is let go.
func (c *SpaceChat) answerSync(asker string, m Obj, roster *Roster) []func() {
	var says []func()
	if c.answers(asker) {
		since, _ := timeIn(m, "since")
		fromAt, _ := timeIn(m, "from")
		var have map[string]bool
		if list, ok := m.Get("have").([]any); ok {
			have = map[string]bool{}
			for _, x := range list {
				if s, ok := x.(string); ok {
					have[s] = true
				}
			}
		}
		var all []*Message
		for _, x := range c.messages {
			if have == nil {
				if x.At > since {
					all = append(all, x)
				}
			} else if (x.At >= fromAt || x.At > since) && !have[firstRunes(x.ID, 12)] {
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
			l := lot
			says = append(says, func() { _ = c.say(Obj{{"t", "hist"}, {"to", asker}, {"m", l}}, false, asker) })
			lot, size = nil, 0
		}
		for _, x := range all {
			for _, j := range x.stored() {
				n := len(JSON(j))
				if size+n > histLot && len(lot) > 0 {
					flush()
				}
				size += n
				lot = append(lot, j)
			}
		}
		if len(lot) > 0 {
			flush()
		}
	}
	if roster.Sig != "" {
		e, _ := intIn(m, "e", 0, VersionMost)
		v, ok := intIn(m, "v", 0, VersionMost)
		if !ok {
			v = -1
		}
		if roster.Epoch > e || (roster.Epoch == e && roster.Version > v) {
			r := roster.JSON()
			says = append(says, func() { _ = c.say(Obj{{"t", "roster"}, {"to", asker}, {"r", r}}, false, asker) })
		}
	}
	return says
}
