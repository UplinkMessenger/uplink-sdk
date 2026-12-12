package uplink

// The automod answers ../vectors/automod.json as every Uplink library must.

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func automodVectors(t *testing.T) Obj {
	t.Helper()
	b, err := os.ReadFile("../vectors/automod.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	return v.(Obj)
}

func rulesOfCase(c Obj) AutomodRules {
	if r := c.Get("rules"); r != nil {
		return AutomodRulesFromJSON(r)
	}
	return AutomodRulesFromJSON(Obj{})
}

func TestVectorAutomodMessages(t *testing.T) {
	cases := automodVectors(t).Get("messages").([]any)
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, x := range cases {
		c := x.(Obj)
		text, _ := c.Str("text")
		got := AutomodCheck(text, rulesOfCase(c))
		var categories []string
		for _, r := range got.Reasons {
			if !slices.Contains(categories, string(r.Category)) {
				categories = append(categories, string(r.Category))
			}
		}
		slices.Sort(categories)
		var want []string
		for _, w := range c.Get("categories").([]any) {
			want = append(want, w.(string))
		}
		action, _ := c.Str("action")
		severity, _ := c.Int("severity")
		if string(got.Action) != action || int64(got.Severity) != severity || !slices.Equal(categories, want) {
			t.Errorf("%q: got %s %d %v, want %s %d %v", text, got.Action, got.Severity, categories, action, severity, want)
		}
	}
}

func TestVectorAutomodNames(t *testing.T) {
	for _, x := range automodVectors(t).Get("names").([]any) {
		c := x.(Obj)
		name, _ := c.Str("name")
		got := AutomodCheckName(name, rulesOfCase(c))
		ok := c.Get("ok") == true
		if got.OK != ok {
			t.Errorf("%q: ok %v, want %v", name, got.OK, ok)
			continue
		}
		if category, _ := c.Str("category"); !ok && string(got.Category) != category {
			t.Errorf("%q: category %q, want %q", name, got.Category, category)
		}
	}
}

func TestVectorAutomodSigned(t *testing.T) {
	s := automodVectors(t).Get("signed").(Obj)
	room, _ := s.Str("room")
	k, _ := s.Int("key")
	keys := keysOfHex(t, load(t).Keys[k].Scalar)
	roster := FirstRoster(keys.PublicHex(), KindText)

	rules := s.Get("rules").(Obj)
	a := SpaceAutomodFromJSON(rules.Get("packet"))
	if a == nil {
		t.Fatal("rules not read")
	}
	if want, _ := rules.Str("bytes"); string(a.SignedBytes(room)) != want {
		t.Errorf("rules' signed bytes:\n got %s\nwant %s", a.SignedBytes(room), want)
	}
	if !a.TrustedFor(room, roster) {
		t.Error("rules not trusted in their room")
	}
	if a.TrustedFor("another-room", roster) {
		t.Error("rules trusted in another room")
	}
	if got, want := string(JSON(a.JSON())), string(JSON(rules.Get("packet"))); got != want {
		t.Errorf("rules written back:\n got %s\nwant %s", got, want)
	}
	if again := SignSpaceAutomod(room, a.Rules, a.Version, keys); again.Sig != a.Sig {
		t.Errorf("RFC 6979: the rules signed again differ: %s", again.Sig)
	}
	// Someone who may not manage the space signs nothing that is believed.
	other, _ := GenerateKeys()
	if SignSpaceAutomod(room, a.Rules, a.Version, other).TrustedFor(room, roster) {
		t.Error("rules signed by a stranger trusted")
	}

	approval := s.Get("approval").(Obj)
	ok := AutomodApprovalFromJSON(approval.Get("packet"))
	if ok == nil {
		t.Fatal("approval not read")
	}
	if want, _ := approval.Str("bytes"); string(ok.SignedBytes(room)) != want {
		t.Errorf("approval's signed bytes:\n got %s\nwant %s", ok.SignedBytes(room), want)
	}
	if !ok.SignedIn(room) || ok.SignedIn("another-room") {
		t.Error("approval signed in the wrong room")
	}
	if got, want := string(JSON(ok.JSON())), string(JSON(approval.Get("packet"))); got != want {
		t.Errorf("approval written back:\n got %s\nwant %s", got, want)
	}
	text, _ := approval.Str("text")
	if !ok.Covers(ok.Edited, text) || ok.Covers(ok.Edited, "other words") || ok.Covers(ok.Edited+1, text) {
		t.Error("the approval covers the wrong words")
	}
	epoch := s.Get("epoch").(Obj)
	e := SpaceAutomodFromJSON(epoch.Get("packet"))
	if want, _ := epoch.Str("bytes"); e == nil || string(e.SignedBytes(room)) != want || string(JSON(e.JSON())) != string(JSON(epoch.Get("packet"))) {
		t.Fatal("rules in an epoch not read and written alike")
	}
	if !e.TrustedFor(room, roster) || e.TrustedFor("another-room", roster) {
		t.Error("rules in an epoch trusted wrongly")
	}
	if again := NextSpaceAutomod(room, e.Rules, nil, true, keys, uint64(e.Epoch)); again.Sig != e.Sig || again.EpochSig != e.EpochSig {
		t.Error("rules in an epoch signed again differ")
	}
	if again := SignAutomodApproval(room, ok.ID, ok.Edited, text, keys); again.Sig != ok.Sig {
		t.Errorf("RFC 6979: the approval signed again differs: %s", again.Sig)
	}
	if !ok.CountsFor("someone", roster) {
		t.Error("the owner's approval doesn't count")
	}

	kinds := s.Get("kinds").(Obj)
	k2 := SpaceAutomodFromJSON(kinds.Get("packet"))
	if k2 == nil {
		t.Fatal("rules with kinds not read")
	}
	if want, _ := kinds.Str("bytes"); string(k2.SignedBytes(room)) != want {
		t.Errorf("kinds' signed bytes:\n got %s\nwant %s", k2.SignedBytes(room), want)
	}
	if !k2.TrustedFor(room, roster) {
		t.Error("rules with kinds not trusted in their room")
	}
	wantKinds := map[AutomodCategory]AutomodAction{AutomodThreat: AutomodBlock, AutomodHarassment: AutomodAllow,
		AutomodProfanity: AutomodHold}
	if !reflect.DeepEqual(k2.Rules.Kinds, wantKinds) {
		t.Errorf("kinds read %v", k2.Rules.Kinds)
	}
	if got, want := string(JSON(k2.JSON())), string(JSON(kinds.Get("packet"))); got != want {
		t.Errorf("rules with kinds written back:\n got %s\nwant %s", got, want)
	}
	if again := SignSpaceAutomod(room, k2.Rules, k2.Version, keys); again.Sig != k2.Sig {
		t.Errorf("RFC 6979: the rules with kinds signed again differ: %s", again.Sig)
	}
}

func TestAutomodAKindSetOnItsOwn(t *testing.T) {
	// Only the kinds, only the actions.
	r := AutomodRulesFromJSON(Obj{{"cat", Obj{{"slur", "hold"}, {"custom", "block"}, {"spam", "loud"},
		{"toString", "block"}, {"hate", int64(1)}}}})
	if want := map[AutomodCategory]AutomodAction{AutomodSlur: AutomodHold}; !reflect.DeepEqual(r.Kinds, want) {
		t.Errorf("kinds read %v", r.Kinds)
	}
	if m := AutomodRulesFromJSON(map[string]any{"cat": map[string]any{"threat": "block", "nope": "hold"}}).Kinds; !reflect.DeepEqual(m, map[AutomodCategory]AutomodAction{AutomodThreat: AutomodBlock}) {
		t.Errorf("kinds read from a map %v", m)
	}
	if got := AutomodRulesFromJSON(Obj{{"cat", []any{"slur"}}}); !reflect.DeepEqual(got, AutomodDefault()) {
		t.Errorf("cat not an object: %+v", got)
	}
	// None set is none sent.
	def := AutomodDefault()
	if def.JSON().Has("cat") {
		t.Error("cat sent with no kinds set")
	}
	def.Kinds = map[AutomodCategory]AutomodAction{AutomodCustom: AutomodBlock, AutomodSpam: "loud"}
	if def.JSON().Has("cat") {
		t.Error("cat sent with no kind rightly set")
	}
	// Round trip, in the kinds' order, and set one by one.
	if back := AutomodRulesFromJSON(r.JSON()); !reflect.DeepEqual(back, r) {
		t.Errorf("round trip %+v", back)
	}
	if got := r.WithKind(AutomodProfanity, AutomodBlock).WithKind(AutomodSlur, "").Kinds; !reflect.DeepEqual(got,
		map[AutomodCategory]AutomodAction{AutomodProfanity: AutomodBlock}) {
		t.Errorf("WithKind %v", got)
	}
	if r.Kinds[AutomodProfanity] != "" || r.WithKind(AutomodCustom, AutomodBlock).Kinds[AutomodCustom] != "" {
		t.Errorf("WithKind changed what it was given, or set a kind that isn't one: %v", r.Kinds)
	}
	if got := string(JSON(r.WithKind(AutomodThreat, AutomodBlock).JSON())); !strings.HasSuffix(got,
		`"cat":{"slur":"hold","threat":"block"}}`) {
		t.Errorf("written %s", got)
	}
	if r.WithKind(AutomodSlur, "").Kinds != nil {
		t.Error("no kind set is not nil")
	}
}

func TestAutomodRulesOnTheWire(t *testing.T) {
	def := AutomodDefault()
	if got := AutomodRulesFromJSON(nil); !reflect.DeepEqual(got, def) {
		t.Errorf("nil: %+v", got)
	}
	if got := AutomodRulesFromJSON(Obj{{"l", "loud"}, {"n", "yes"}, {"ai", "all"}}); !reflect.DeepEqual(got, def) {
		t.Errorf("not understood: %+v", got)
	}
	r := AutomodRulesFromJSON(Obj{{"l", "strict"}, {"b", []any{" a ", int64(7), "", "b"}}, {"h", []any{"c"}},
		{"n", false}, {"ai", "act"}})
	want := AutomodRules{Level: AutomodStrict, Block: []string{"a", "b"}, Hold: []string{"c"}, Names: false, AI: AutomodAIAct}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("read %+v", r)
	}
	if back := AutomodRulesFromJSON(r.JSON()); !reflect.DeepEqual(back, r) {
		t.Errorf("round trip %+v", back)
	}
	many := make([]any, 300)
	for i := range many {
		many[i] = "w" + strconv.Itoa(i)
	}
	if n := len(AutomodRulesFromJSON(Obj{{"b", many}}).Block); n != AutomodWordsMost {
		t.Errorf("%d words kept", n)
	}
	// Cut in code points, and trimmed as JavaScript trims (U+FEFF yes, U+0085 no).
	long := strings.Repeat("é", 70)
	got := AutomodRulesFromJSON(Obj{{"h", []any{long, "\ufeffx\u00a0", "y\u0085"}}}).Hold
	if len([]rune(got[0])) != AutomodWordLength || got[1] != "x" || got[2] != "y\u0085" {
		t.Errorf("words %q", got)
	}
	// What is signed is what every reader reads back.
	keys, _ := GenerateKeys()
	a := SignSpaceAutomod("room", AutomodRules{Level: "loud", Block: []string{" spaced "}}, 1, keys)
	read := SpaceAutomodFromJSON(func() any { v, _ := ParseJSON(JSON(a.JSON())); return v }())
	if read == nil || !read.TrustedFor("room", FirstRoster(keys.PublicHex(), KindText)) || read.Rules.Block[0] != "spaced" {
		t.Errorf("signed rules not read back alike: %+v", read)
	}
}

func TestAutomodReasons(t *testing.T) {
	v := AutomodCheck("n1gg3r", AutomodDefault())
	if len(v.Reasons) == 0 || v.Reasons[0].Match != "n****r" {
		t.Errorf("match %+v", v.Reasons)
	}
	// The worst first, and those of a severity in the lexicon's order.
	v = AutomodCheck("you are a stupid bitch, fuck", AutomodDefault())
	var got []string
	for _, r := range v.Reasons {
		got = append(got, string(r.Category)+":"+strconv.Itoa(r.Severity)+":"+r.Match)
	}
	if strings.Join(got, " ") != "harassment:3:stupid bitch harassment:2:b***h harassment:2:s****d profanity:2:f**k" {
		t.Errorf("reasons %v", got)
	}
	if n := AutomodCheckName("xX_n1gger_Xx", AutomodDefault()); n.OK || n.Match != "n****r" {
		t.Errorf("name %+v", n)
	}
	if s := AutomodStandIn("0123456789abcdef"); s != "Member 0123" {
		t.Errorf("stand-in %q", s)
	}
}

// A chat with no hub, in a space whose owner is owner, hearing what it is told and keeping what it emits.
type heardChat struct {
	*SpaceChat
	space  Space
	events []ChatEvent
}

func automodChat(t *testing.T, me string, owner *Keys, space Space) *heardChat {
	t.Helper()
	c := bareChat(me, FirstRoster(owner.PublicHex(), KindText))
	c.space, c.room = space, space.ChatRoom()
	h := &heardChat{SpaceChat: c, space: space}
	c.On(func(e ChatEvent) { h.events = append(h.events, e) })
	return h
}

func (h *heardChat) hear(from string, what Obj) []ChatEvent {
	h.events = nil
	sealed, err := Seal(h.space.Key(), JSON(what))
	if err != nil {
		panic(err)
	}
	h.heard(from, sealed)
	return h.events
}

func kinds(es []ChatEvent) string {
	var out []string
	for _, e := range es {
		out = append(out, reflect.TypeOf(e).Name())
	}
	return strings.Join(out, " ")
}

// words answers what the automod reads of the message with id, as it stands here; "kys" where it isn't yet.
func (h *heardChat) words(id string) string {
	if m, ok := h.held[id]; ok {
		return AutomodText(*m)
	}
	if m, ok := h.byID[id]; ok {
		return AutomodText(*m)
	}
	return "kys"
}

func (h *heardChat) shown(id string) bool { _, ok := h.Message(id); return ok }

func (h *heardChat) heldIDs() []string {
	var out []string
	for _, x := range h.Held() {
		out = append(out, x.Message.ID)
	}
	return out
}

func writes(id, text string, at uint64) Obj {
	return Obj{{"t", "msg"}, {"id", id}, {"x", text}, {"at", at}, {"n", "Writer"}}
}

func TestTheChatHoldsWhatTheAutomodHoldsUntilItIsLetThrough(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Automod", owner))
	member := "1111111111111111111111111111111a"

	// Held: kept out of the messages, in the held list, with why.
	if got := kinds(h.hear(member, writes("m1", "you are a stupid bitch", 1))); got != "HeldEvent" {
		t.Fatalf("events %s", got)
	}
	if h.shown("m1") || !slices.Equal(h.heldIDs(), []string{"m1"}) {
		t.Fatalf("m1 shown or not held: %v", h.heldIDs())
	}
	if v := h.Held()[0].Verdict; v.Action != AutomodHold || v.Reasons[0].Category != AutomodHarassment {
		t.Errorf("verdict %+v", v)
	}
	// Fine: shown. The owner's, never looked at.
	h.hear(member, writes("m2", "hello", 2))
	h.hear(owner.ID(), writes("m3", "kys", 3))
	if !h.shown("m2") || !h.shown("m3") {
		t.Error("fine words, or the owner's, not shown")
	}

	// Edited into what it holds: out of sight, held.
	if got := kinds(h.hear(member, Obj{{"t", "edit"}, {"id", "m2"}, {"x", "go kill yourself"}, {"ed", uint64(10)}})); got != "DeletedEvent HeldEvent" {
		t.Errorf("edit into held: %s", got)
	}
	if h.shown("m2") || !slices.Equal(h.heldIDs(), []string{"m1", "m2"}) {
		t.Errorf("m2 not held after its edit: %v", h.heldIDs())
	}
	// A held message edited into fine words by its writer is let through; by anyone else, not.
	if got := kinds(h.hear("someone else", Obj{{"t", "edit"}, {"id", "m1"}, {"x", "lovely"}, {"ed", uint64(11)}})); got != "" {
		t.Errorf("someone else's edit: %s", got)
	}
	got := h.hear(member, Obj{{"t", "edit"}, {"id", "m1"}, {"x", "you are lovely"}, {"ed", uint64(11)}})
	if kinds(got) != "ReleasedEvent MessageEvent" || got[0].(ReleasedEvent).By != member {
		t.Errorf("edit into fine: %s", kinds(got))
	}
	if m, _ := h.Message("m1"); m.Text != "you are lovely" || m.Automod != nil {
		t.Errorf("m1 %+v", m)
	}

	// An approval counts from the owner, as the message stood when approved.
	stranger, _ := GenerateKeys()
	amok := func(k *Keys, id string, edited uint64) Obj {
		return Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, id, edited, h.words(id), k).JSON()}}
	}
	if got := kinds(h.hear(stranger.ID(), amok(stranger, "m2", 10))); got != "" || !slices.Contains(h.heldIDs(), "m2") {
		t.Errorf("a stranger's approval: %s", got)
	}
	if got := kinds(h.hear(owner.ID(), amok(stranger, "m2", 10))); got != "" {
		t.Errorf("an approval passed on live by another: %s", got)
	}
	if got := kinds(h.hear(owner.ID(), amok(owner, "m2", 9))); got != "" {
		t.Errorf("an approval of an older edit: %s", got)
	}
	got = h.hear(owner.ID(), amok(owner, "m2", 10))
	if kinds(got) != "ReleasedEvent MessageEvent" || got[0].(ReleasedEvent).By != owner.ID() || !h.shown("m2") {
		t.Errorf("the owner's approval: %s", kinds(got))
	}
	// Edited again into what it holds: the approval was of the words before.
	if got := kinds(h.hear(member, Obj{{"t", "edit"}, {"id", "m2"}, {"x", "kys"}, {"ed", uint64(20)}})); got != "DeletedEvent HeldEvent" {
		t.Errorf("edited after its approval: %s", got)
	}

	// An approval that comes before its message: the message is shown when it comes.
	h.hear(owner.ID(), amok(owner, "m4", 0))
	if got := kinds(h.hear(member, writes("m4", "kys", 4))); got != "MessageEvent" {
		t.Errorf("approved before it came: %s", got)
	}

	// A held message taken away: by its writer, or the owner; not by someone else.
	h.hear("someone else", Obj{{"t", "del"}, {"id", "m2"}})
	if !slices.Contains(h.heldIDs(), "m2") {
		t.Error("someone else took a held message away")
	}
	if got := kinds(h.hear(member, Obj{{"t", "del"}, {"id", "m2"}})); got != "DeletedEvent" || len(h.heldIDs()) != 0 {
		t.Errorf("its writer's deletion: %s %v", got, h.heldIDs())
	}

	// Names: unfit ones are shown as a stand-in, but not the owner's.
	got = h.hear(member, Obj{{"t", "hi"}, {"n", "xX_n1gger_Xx"}, {"a", false}})
	if p := got[0].(HelloEvent).Person; p.Name != "Member 1111" {
		t.Errorf("name %q", p.Name)
	}
	h.hear(member, Obj{{"t", "msg"}, {"id", "m5"}, {"x", "hi"}, {"at", uint64(5)}, {"n", "n1gger"}})
	if m, _ := h.Message("m5"); m.Name != "Member 1111" {
		t.Errorf("message name %q", m.Name)
	}
	if p := h.hear(owner.ID(), Obj{{"t", "hi"}, {"n", "n1gger"}})[0].(HelloEvent).Person; p.Name != "n1gger" {
		t.Errorf("the owner's name %q", p.Name)
	}
}

func TestTheAutomodsRulesAreTheOwnersOrAnAdmins(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Automod", owner))
	member, _ := GenerateKeys()
	h.hear(member.ID(), writes("m1", "kys", 1))
	h.hear(member.ID(), writes("m2", "buy my mixtape", 2))
	rules := func(k *Keys, r AutomodRules, v int64) Obj {
		return Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, r, v, k).JSON()}}
	}
	off := AutomodDefault()
	off.Level = AutomodOff
	if got := kinds(h.hear(member.ID(), rules(member, off, 5))); got != "" || h.Automod().Level != AutomodStandard {
		t.Errorf("a member's rules: %s", got)
	}
	// Another room's: not these.
	other := Obj{{"t", "automod"}, {"a", SignSpaceAutomod("another-room", off, 5, owner).JSON()}}
	if got := kinds(h.hear(owner.ID(), other)); got != "" {
		t.Errorf("another room's rules: %s", got)
	}
	// The owner's own words: held what was fine; whoever passes them on.
	mine := AutomodDefault()
	mine.Block = []string{"mixtape"}
	h.hear(member.ID(), writes("m0", "a mixtape", 0))
	got := h.hear(member.ID(), rules(owner, mine, 1))
	if kinds(got) != "AutomodEvent" || len(h.Automod().Block) != 1 {
		t.Errorf("the owner's rules: %s", kinds(got))
	}
	h.hear(member.ID(), writes("m3", "another mixtape", 3))
	if h.shown("m3") || !h.shown("m0") {
		t.Error("the space's own words not held from then on")
	}
	// Turned off: everything held let through, in order. An older version changes nothing.
	got = h.hear(owner.ID(), rules(owner, off, 2))
	if kinds(got) != "AutomodEvent ReleasedEvent MessageEvent ReleasedEvent MessageEvent" {
		t.Errorf("turned off: %s", kinds(got))
	}
	if len(h.heldIDs()) != 0 || !h.shown("m1") || !h.shown("m2") || !h.shown("m3") {
		t.Errorf("still held %v", h.heldIDs())
	}
	if got := kinds(h.hear(owner.ID(), rules(owner, mine, 1))); got != "" || h.Automod().Level != AutomodOff {
		t.Errorf("an older version: %s", got)
	}
	if h.MayReview() {
		t.Error("a member may review")
	}
}

func TestACatchingUpHandsOnHeldMessagesTheirApprovalsAndTheRules(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Automod", owner))
	member := "1111111111111111111111111111111a"
	h.hear(member, writes("m1", "hello", 1))
	h.hear(member, writes("m2", "kys", 2))
	h.hear(member, writes("m3", "you are a stupid bitch", 3))
	h.hear(owner.ID(), Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, "m3", 0, "you are a stupid bitch", owner).JSON()}})
	h.hear(owner.ID(), Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, "gone", 0, "x", owner).JSON()}})
	h.hear(owner.ID(), Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, AutomodDefault(), 2, owner).JSON()}})

	answer := func(amv any) []Obj {
		h.mu.Lock()
		defer h.mu.Unlock()
		ask := Obj{{"t", "sync?"}, {"since", uint64(0)}, {"v", int64(0)}, {"av", 0}, {"pv", 0}}
		if amv != nil {
			ask = append(ask, Field{"amv", amv})
		}
		return h.answerSync("asker", ask, h.roster)
	}
	got := answer(int64(0))
	var ts []string
	for _, p := range got {
		x, _ := p.Str("t")
		ts = append(ts, x)
	}
	if strings.Join(ts, " ") != "hist amoks automod" {
		t.Fatalf("answered %v", ts)
	}
	var ids []string
	for _, x := range got[0].Get("m").([]any) {
		id, _ := x.(Obj).Str("id")
		ids = append(ids, id)
	}
	if strings.Join(ids, ",") != "m1,m2,m3" {
		t.Errorf("handed on %v", ids)
	}
	if a := got[1].Get("a").([]any); len(a) != 1 || a[0].(Obj).Get("m") != "m3" {
		t.Errorf("approvals %s", JSON(a))
	}
	if v, _ := got[2].Get("a").(Obj).Int("v"); v != 2 {
		t.Errorf("rules version %d", v)
	}
	// The asker has these rules already, or is an older build that didn't say.
	if len(answer(int64(2))) != 2 || len(answer(nil)) != 3 {
		t.Error("rules handed on wrongly")
	}

	// A newcomer handed all that shows what the approval let through, and holds the rest. (Unsigned words: taken from
	// their own writer, who hands the history on here.)
	late := automodChat(t, "asker", owner, h.space)
	for _, p := range got {
		late.hear(member, p)
	}
	if !late.shown("m1") || !late.shown("m3") || !slices.Equal(late.heldIDs(), []string{"m2"}) {
		t.Errorf("newcomer: held %v", late.heldIDs())
	}
	if late.Automod().Level != AutomodStandard || late.automod == nil || late.automod.Version != 2 {
		t.Error("newcomer didn't take the rules")
	}
}

func TestAnAmoksLotFitsOnePacket(t *testing.T) {
	keys, _ := GenerateKeys()
	var a []any
	for i := range approvalLot {
		a = append(a, SignAutomodApproval("0123456789abcdef", strings.Repeat("f", 15)+strconv.Itoa(i%10), 1765400000000, "x", keys).JSON())
	}
	packet := JSON(Obj{{"t", "amoks"}, {"to", strings.Repeat("a", 32)}, {"a", a}})
	sealed, _ := Seal(make([]byte, 32), packet)
	if n := len(sealed); n == 0 || n > histLot {
		t.Errorf("an amoks lot of %d is %d bytes sealed", approvalLot, n)
	}
}

func TestAnApprovalThatDoesntCountKeepsNoModeratorsOut(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Automod", owner))
	member, _ := GenerateKeys()
	amok := func(k *Keys, id string, edited uint64) Obj {
		return Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, id, edited, h.words(id), k).JSON()}}
	}
	huge := uint64(1) << 52

	// Its writer approves their own held message, for every edit to come: not kept, and the owner's still counts.
	h.hear(member.ID(), writes("m1", "kys", 1))
	if got := kinds(h.hear(member.ID(), amok(member, "m1", huge))); got != "" || len(h.approvals["m1"]) != 0 {
		t.Errorf("a self-signed approval: %s, %d kept", got, len(h.approvals["m1"]))
	}
	if got := kinds(h.hear(owner.ID(), amok(owner, "m1", 0))); got != "ReleasedEvent MessageEvent" {
		t.Errorf("the owner's approval after a member's: %s", got)
	}

	// Before its message came, anyone's is kept, one per signer, eight at most: the first received goes. The owner's
	// still counts, and catching someone up hands on every one kept.
	var strangers []*Keys
	for range 9 {
		k, _ := GenerateKeys()
		strangers = append(strangers, k)
		h.hear(k.ID(), amok(k, "m2", huge))
	}
	h.hear(strangers[3].ID(), amok(strangers[3], "m2", 1)) // older than its own: changes nothing
	kept := h.approvals["m2"]
	if len(kept) != approvalSigners || kept[0].By != strangers[1].ID() || kept[2].Edited != huge {
		t.Fatalf("kept %d approvals", len(kept))
	}
	// A signer's newer one goes to the back, so the first received is the next to go.
	h.hear(strangers[1].ID(), amok(strangers[1], "m2", huge+1))
	if kept = h.approvals["m2"]; len(kept) != approvalSigners || kept[0].By != strangers[2].ID() ||
		kept[approvalSigners-1].By != strangers[1].ID() || kept[approvalSigners-1].Edited != huge+1 {
		t.Fatalf("a signer's newer approval not at the back")
	}
	h.hear(member.ID(), writes("m2", "kys", 2))
	if !slices.Contains(h.heldIDs(), "m2") {
		t.Fatal("approved by strangers")
	}
	if got := kinds(h.hear(owner.ID(), amok(owner, "m2", 0))); got != "ReleasedEvent MessageEvent" {
		t.Errorf("the owner's approval after strangers': %s", got)
	}
	h.mu.Lock()
	answer := h.answerSync("asker", Obj{{"t", "sync?"}, {"since", uint64(0)}, {"amv", int64(0)}}, h.roster)
	h.mu.Unlock()
	handed := 0
	for _, p := range answer {
		if x, _ := p.Str("t"); x == "amoks" {
			handed += len(p.Get("a").([]any))
		}
	}
	if handed != 1+approvalSigners {
		t.Errorf("handed on %d approvals", handed)
	}
}

func TestRulesSignedByAnAdminWaitForTheRosterThatMakesThemOne(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Automod", owner))
	admin, _ := GenerateKeys()
	h.hear("1111111111111111111111111111111a", writes("m1", "kys", 1))
	off := AutomodDefault()
	off.Level = AutomodOff
	older := off
	older.Hold = []string{"older"}

	// A member signs rules of their own with a huge version: kept waiting, never trusted, and they keep no one's out.
	member, _ := GenerateKeys()
	strict := AutomodDefault()
	strict.Level = AutomodStrict
	h.hear(member.ID(), Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, strict, 1<<50, member).JSON()}})

	// Before the roster naming them admin: kept waiting, not taken.
	h.hear(admin.ID(), Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, older, 1, admin).JSON()}})
	if got := kinds(h.hear(admin.ID(), Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, off, 2, admin).JSON()}})); got != "" {
		t.Errorf("rules before their signer is admin: %s", got)
	}
	if h.Automod().Level != AutomodStandard || len(h.heldIDs()) != 1 {
		t.Fatal("rules taken before their signer is admin")
	}
	// Rules signed wrongly never wait.
	forged := SignSpaceAutomod(h.room, AutomodDefault(), 3, admin)
	forged.Sig = strings.Repeat("0", 128)
	h.hear(admin.ID(), Obj{{"t", "automod"}, {"a", forged.JSON()}})

	// The roster naming them admin comes: the newest waiting rules are taken, and what they let through shown.
	next := h.Roster().Next()
	next.GrantAdmin(owner, admin.ID())
	roster := Obj{{"t", "roster"}, {"r", next.SignedBy(owner).JSON()}}
	got := h.hear(owner.ID(), roster)
	if kinds(got) != "RosterEvent AutomodEvent ReleasedEvent MessageEvent" {
		t.Fatalf("roster: %s", kinds(got))
	}
	if r := h.Automod(); r.Level != AutomodOff || len(r.Hold) != 0 || h.automod.Version != 2 {
		t.Errorf("rules taken: %+v", r)
	}
	// What they overtook is dropped; the member's, newer but untrusted, still waits.
	if len(h.rulesWaiting) != 1 || h.rulesWaiting[0].By != member.ID() {
		t.Errorf("%d rules waiting", len(h.rulesWaiting))
	}
	// Each signer's newest waits, the newest at the back; past eight signers the first received goes.
	var signers []*Keys
	for range rulesSigners {
		k, _ := GenerateKeys()
		signers = append(signers, k)
		h.hear(k.ID(), Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, strict, 10, k).JSON()}})
	}
	h.hear(signers[0].ID(), Obj{{"t", "automod"}, {"a", SignSpaceAutomod(h.room, strict, 11, signers[0]).JSON()}})
	if len(h.rulesWaiting) != rulesSigners || h.rulesWaiting[0].By != signers[1].ID() ||
		h.rulesWaiting[rulesSigners-1].By != signers[0].ID() || h.rulesWaiting[rulesSigners-1].Version != 11 {
		t.Errorf("waiting %d", len(h.rulesWaiting))
	}
	if !h.shown("m1") {
		t.Error("what the rules let through not shown")
	}
}

func TestOnesOwnEditIsLookedAtAsASendIs(t *testing.T) {
	owner, _ := GenerateKeys()
	space := CreateSpace("Automod", owner)
	member, _ := GenerateKeys()
	h := automodChat(t, member.ID(), owner, space)
	mine := msg("m1", member.ID(), "hello", 1)
	h.mu.Lock()
	h.take(mine)
	h.mu.Unlock()
	// The edit is checked before anything is said, so a refused one needs no hub.
	var blocked *AutomodBlockedError
	if err := h.Edit("m1", "n1gg3r"); !errors.As(err, &blocked) || blocked.Verdict.Reasons[0].Category != AutomodSlur {
		t.Fatalf("a blocked edit: %v", err)
	}
	if m, _ := h.Message("m1"); m.Text != "hello" || m.Automod != nil {
		t.Errorf("a refused edit changed it: %+v", m)
	}
	// What it would hold, and the owner's own edits, are said: the live test tries those.
}

func TestARosterThatMakesTheApproverAModeratorLetsThroughWhatIsHeld(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Automod", owner))
	moderator, _ := GenerateKeys()
	h.hear(moderator.ID(), Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, "m1", 0, "kys", moderator).JSON()}})
	if got := kinds(h.hear("1111111111111111111111111111111a", writes("m1", "kys", 1))); got != "HeldEvent" {
		t.Fatalf("before: %s", got)
	}
	next := h.Roster().Next()
	next.Assigned[moderator.ID()] = RoleModerator
	if got := kinds(h.hear(owner.ID(), Obj{{"t", "roster"}, {"r", next.SignedBy(owner).JSON()}})); got != "RosterEvent ReleasedEvent MessageEvent" {
		t.Errorf("after: %s", got)
	}
}

func TestTheAutomodsVersionsAndTimesAreWholeNumbersEveryLibraryHolds(t *testing.T) {
	keys, _ := GenerateKeys()
	rules := string(JSON(SignSpaceAutomod("room", AutomodDefault(), 1, keys).JSON()))
	ok := string(JSON(SignAutomodApproval("room", "a1", 1, "x", keys).JSON()))
	read := func(text string) any { v, _ := ParseJSON([]byte(text)); return v }
	if SpaceAutomodFromJSON(read(rules)) == nil || AutomodApprovalFromJSON(read(ok)) == nil {
		t.Fatal("not read at all")
	}
	for _, n := range []string{"1.0", "1e0", "-1", "9007199254740992", `"1"`} {
		if SpaceAutomodFromJSON(read(strings.Replace(rules, `"v":1`, `"v":`+n, 1))) != nil {
			t.Errorf("rules of version %s read", n)
		}
		if AutomodApprovalFromJSON(read(strings.Replace(ok, `"e":1`, `"e":`+n, 1))) != nil {
			t.Errorf("an approval of %s read", n)
		}
	}
}

func TestWhatTheAutomodHoldsIsHeldToTheSignaturesToo(t *testing.T) {
	owner, _ := GenerateKeys()
	w, _ := GenerateKeys()
	other, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Held", owner))
	hear := func(from, text string) string {
		h.events = nil
		sealed, err := Seal(h.space.Key(), []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		h.heard(from, sealed)
		return kinds(h.events)
	}
	sign := func(k *Keys, kind string, fields Obj) string { return SignPacket(k, h.room, kind, fields) }
	rude := "you are a stupid bitch"
	// Too big for a history to carry its fields beside its packet: its entry there has no id of its own.
	big := append(fieldsOf("m1", rude, 1), Field{"pad", strings.Repeat("x", 30_000)})
	if got := hear("hub", sign(w, "msg", big)); got != "HeldEvent" {
		t.Fatalf("held: %s", got)
	}
	// A comment on what is held waits with it.
	if got := hear("hub", sign(other, "msg", append(fieldsOf("m3", "well said", 3), Field{"th", "m1"}))); got != "" {
		t.Errorf("a comment on what is held: %s", got)
	}
	// Only its writer's signature changes it, or a moderator's takes it away.
	edit := Obj{{"id", "m1"}, {"x", "have a nice day"}, {"ed", uint64(9)}}
	for _, text := range []string{sign(other, "edit", edit), string(JSON(append(Obj{{"t", "edit"}}, edit...))),
		sign(other, "del", Obj{{"id", "m1"}}), `{"t":"del","id":"m1"}`} {
		if got := hear(w.ID(), text); got != "" || len(h.Held()) != 1 || h.Held()[0].Message.Text != rude {
			t.Errorf("%.60s: %s", text, got)
		}
	}
	// An edit older than the one held isn't taken; its writer's later one is, and is fine.
	fix := func(x string, ed uint64) string {
		return hear("hub", sign(w, "edit", Obj{{"id", "m2"}, {"x", x}, {"ed", ed}}))
	}
	hear("hub", sign(w, "msg", fieldsOf("m2", rude, 2)))
	if a, b, c := fix("ok you dumb bitch", 20), fix("have a nice day", 10), fix("have a nice day", 30); a != "" || b != "" || c != "ReleasedEvent MessageEvent" {
		t.Errorf("edits: %q %q %q", a, b, c)
	}
	// Let through, it is shown, and the comment after it.
	ok := Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, "m1", 0, rude, owner).JSON()}}
	if got := hear(owner.ID(), string(JSON(ok))); got != "ReleasedEvent MessageEvent MessageEvent" {
		t.Errorf("let through: %s", got)
	}

	// A latecomer is handed the packets and the approval.
	h.mu.Lock()
	answer := h.answerSync("late", Obj{{"t", "sync?"}, {"since", uint64(0)}}, h.roster)
	h.mu.Unlock()
	late := automodChat(t, "late", owner, h.space)
	for _, p := range answer {
		late.hear("me", p)
	}
	var got []string
	for _, m := range late.Messages() {
		got = append(got, fmt.Sprint(m.ID, " ", m.Text, " ", m.Signed))
	}
	if strings.Join(got, "|") != "m1 "+rude+" true|m2 have a nice day true|m3 well said true" || len(late.Held()) != 0 {
		t.Errorf("a latecomer has %v, %d held", got, len(late.Held()))
	}
}

func TestAnApprovalLetsThroughOnlyTheWordsItWasGivenFor(t *testing.T) {
	owner, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Holes", owner))
	member := "1111111111111111111111111111111a"
	ok := func(text string) Obj {
		return Obj{{"t", "amok"}, {"a", SignAutomodApproval(h.room, "m1", 0, text, owner).JSON()}}
	}
	// The approval comes first, then other words its writer signed under the same id and time; then it comes again.
	h.hear(owner.ID(), ok("you are a stupid bitch"))
	if got := kinds(h.hear(member, writes("m1", "n1gg3r", 1))); got != "HeldEvent" {
		t.Errorf("other words: %s", got)
	}
	if got := kinds(h.hear(owner.ID(), ok("you are a stupid bitch"))); got != "" || h.shown("m1") {
		t.Errorf("said again: %s", got)
	}
	if got := kinds(h.hear(owner.ID(), ok("n1gg3r"))); got != "ReleasedEvent MessageEvent" {
		t.Errorf("one of its own words: %s", got)
	}
}

func TestNoAdminsVersionKeepsTheOwnerFromSettingTheRules(t *testing.T) {
	owner, _ := GenerateKeys()
	admin, _ := GenerateKeys()
	second, _ := GenerateKeys()
	h := automodChat(t, "me", owner, CreateSpace("Holes", owner))
	level := func(l AutomodLevel) AutomodRules { r := AutomodDefault(); r.Level = l; return r }
	next := func(l AutomodLevel, before *SpaceAutomod, k *Keys, now uint64) *SpaceAutomod {
		return NextSpaceAutomod(h.room, level(l), before, k == owner, k, now)
	}
	tell := func(a *SpaceAutomod) AutomodLevel {
		h.hear("hub", Obj{{"t", "automod"}, {"a", a.JSON()}})
		return h.Automod().Level
	}
	both := h.Roster().Next()
	both.GrantAdmin(owner, admin.ID())
	both.GrantAdmin(owner, second.ID())
	both = both.SignedBy(owner)
	h.hear(owner.ID(), Obj{{"t", "roster"}, {"r", both.JSON()}})

	// An admin at the highest version: no other admin goes past it, the owner does.
	top := SignSpaceAutomod(h.room, level(AutomodOff), TimeMost, admin)
	if got := tell(top); got != AutomodOff || next(AutomodStrict, top, second, 1000) != nil {
		t.Fatalf("at the highest version: %s", got)
	}
	first := next(AutomodStrict, top, owner, 1000)
	if got := tell(first); got != AutomodStrict || first.Epoch != 1000 || first.Version != 1 {
		t.Errorf("the owner's: %s", got)
	}
	// Nobody else starts an epoch, nor moves the owner's to another number, or to another space.
	es := func(k *Keys, room string) string {
		return hex.EncodeToString(k.Sign(SpaceAutomodEpochMessage(k.PublicHex(), room, 2000)))
	}
	for _, sig := range []string{es(admin, h.room), first.EpochSig, es(owner, "another")} {
		if got := tell(signSpaceAutomodIn(h.room, level(AutomodOff), 1, 2000, sig, admin)); got != AutomodStrict {
			t.Errorf("an epoch not the owner's: %s", got)
		}
	}
	// An admin goes on in the owner's epoch; an owner whose clock is behind still goes past it.
	on := next(AutomodRelaxed, first, admin, 5000)
	if got := tell(on); got != AutomodRelaxed || on.Epoch != 1000 || on.Version != 2 || next(AutomodOff, on, owner, 10).Epoch != 1001 {
		t.Errorf("an admin's next: %s", got)
	}
	// Their signer put out: the rules are let go, here as for a newcomer; the next admin goes on from them.
	out := both.Next()
	delete(out.Assigned, admin.ID())
	delete(out.AdminGrants, admin.ID())
	if got := kinds(h.hear(owner.ID(), Obj{{"t", "roster"}, {"r", out.SignedBy(owner).JSON()}})); got != "RosterEvent AutomodEvent" {
		t.Errorf("put out: %s", got)
	}
	if h.Automod().Level != AutomodStandard || h.automodGone == nil || tell(on) != AutomodStandard {
		t.Error("rules of one put out not let go")
	}
	after := next(AutomodOff, h.automodGone, second, 5000)
	if got := tell(after); got != AutomodOff || after.Epoch != 1000 || after.Version != 3 || h.automodGone != nil {
		t.Errorf("the next admin's: %s", got)
	}
}

func TestVectorAutomodTexts(t *testing.T) {
	texts := automodVectors(t).Get("texts").([]any)
	for _, x := range texts {
		c := x.(Obj)
		about, _ := c.Str("about")
		want, _ := c.Str("text")
		h, _ := c.Str("h")
		m, ok := MessageFromJSON(c.Get("message").(Obj), "someone")
		if got := AutomodText(m); !ok || got != want || AutomodWords(got) != h {
			t.Errorf("%s: read %q, want %q", about, got, want)
		}
	}
	if len(texts) == 0 {
		t.Error("no texts")
	}
}
