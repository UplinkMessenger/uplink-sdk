package uplink

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSealsAndOpens(t *testing.T) {
	key := RandomBytes(32)
	sealed, err := Seal(key, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if string(Open(key, sealed)) != "hello" {
		t.Error("not opened")
	}
	if Open(RandomBytes(32), sealed) != nil {
		t.Error("opened with another key")
	}
	if Open(key, sealed[:10]) != nil {
		t.Error("opened a scrap")
	}
}

func TestSealAnswersAnErrorForAWrongKey(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33} {
		if out, err := Seal(make([]byte, n), []byte("hello")); !errors.Is(err, ErrBadKey) || out != nil {
			t.Errorf("a key of %d bytes: %v", n, err)
		}
	}
	if _, err := SealWithNonce(make([]byte, 32), make([]byte, 11), nil); err == nil {
		t.Error("a nonce of 11 bytes")
	}
}

func TestSignsAndVerifies(t *testing.T) {
	k, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	sig := k.Sign([]byte("words"))
	if len(sig) != 64 || !Verify(k.Public(), []byte("words"), sig) || Verify(k.Public(), []byte("other"), sig) {
		t.Error("signature")
	}
	if len(k.ID()) != 32 || len(k.Public()) != 33 {
		t.Error("sizes")
	}
	back, err := KeysFromHex(k.ScalarHex())
	if err != nil || back.PublicHex() != k.PublicHex() {
		t.Error("from hex")
	}
	if _, err := KeysFromHex("00"); !errors.Is(err, ErrBadKey) {
		t.Errorf("a bad key: %v", err)
	}
}

func TestALinkComesBackAsTheSpace(t *testing.T) {
	k, _ := GenerateKeys()
	s := CreateSpace("Global chat ✓", k)
	if back, err := SpaceFromLink(s.Link()); err != nil || back != s {
		t.Errorf("%+v %v", back, err)
	}
	v := CreateSpace("x", nil).WithKind(KindVoice).OnRelay("relay.example.com")
	if back, err := SpaceFromLink(v.Link()); err != nil || back != v {
		t.Errorf("%+v %v", back, err)
	}
	if s.OwnerID() != k.ID() {
		t.Error("owner id")
	}
}

func TestTheOwnerSignsAndIsBelieved(t *testing.T) {
	owner, _ := GenerateKeys()
	r := FirstRoster(owner.PublicHex(), KindText)
	n := r.Next()
	someone := strings.Repeat("00", 16)
	n.Banned[someone] = true
	s := n.SignedBy(owner)
	if !s.TrustedFor(owner.PublicHex()) || s.Can(someone, PermChat) {
		t.Error("signed roster")
	}
	j, _ := ParseJSON(JSON(s.JSON()))
	if back := RosterFromJSON(j); back == nil || !back.TrustedFor(owner.PublicHex()) {
		t.Error("read back")
	}
	stranger, _ := GenerateKeys()
	if r.Next().SignedBy(stranger).TrustedFor(owner.PublicHex()) {
		t.Error("a stranger's roster believed")
	}
}

func TestAdminsNeedTheOwnersGrant(t *testing.T) {
	owner, _ := GenerateKeys()
	admin, _ := GenerateKeys()
	n := FirstRoster(owner.PublicHex(), KindText).Next()
	n.GrantAdmin(owner, admin.ID())
	s := n.SignedBy(owner)
	if !s.TrustedFor(owner.PublicHex()) || !s.CanManage(admin.ID()) || s.RoleOf(admin.ID()).ID != RoleAdmin {
		t.Error("granted admin")
	}
	forged := FirstRoster(owner.PublicHex(), KindText).Next()
	forged.Assigned[admin.ID()] = RoleAdmin
	if forged.SignedBy(owner).TrustedFor(owner.PublicHex()) {
		t.Error("an admin with no grant believed")
	}
}

func TestAReadOnlyRoomsGrantsAreSigned(t *testing.T) {
	owner, _ := GenerateKeys()
	ro := CreateSpace("News", owner).ReadOnlyRoom()
	if err := ro.Grant(owner, strings.Repeat("ab", 16)); err != nil {
		t.Fatal(err)
	}
	if ro.GrantsVersion != 1 || ro.GrantsSig == "" {
		t.Error("grant")
	}
	other, _ := GenerateKeys()
	var na ErrNotAllowed
	if err := ro.Grant(other, strings.Repeat("cd", 16)); !errors.As(err, &na) {
		t.Errorf("a stranger granted: %v", err)
	}
	if CreateSpace("No owner", nil).ReadOnlyRoom() != nil {
		t.Error("a read-only room with no owner")
	}
}

func TestJSONIsTheAppsOwn(t *testing.T) {
	got := string(JSON(map[string]any{"b": "</a>\u2028\"\\\x01", "a": []any{1, true, nil, 1.5}}))
	want := `{"a":[1,true,null,1.5],"b":"</a>` + "\u2028" + `\"\\\u0001"}`
	if got != want {
		t.Errorf("\n%s\n%s", got, want)
	}
	v, err := ParseJSON([]byte(`{"z":1,"a":{"y":[2],"b":"x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(JSON(v)) != `{"z":1,"a":{"y":[2],"b":"x"}}` {
		t.Errorf("order not kept: %s", JSON(v))
	}
}

func TestJSONIsReadOnlySoDeep(t *testing.T) {
	nested := func(n int) string { return strings.Repeat(`{"a":[`, n/2) + strings.Repeat(`]}`, n/2) }
	if v, err := ParseJSON([]byte(nested(64))); err != nil || depthOf(v) != 64 {
		t.Errorf("64 deep: %v, %d", err, depthOf(v))
	}
	for _, text := range []string{nested(66), "[" + nested(64) + "]", strings.Repeat("[", 1_000_000)} {
		if _, err := ParseJSON([]byte(text)); err == nil {
			t.Errorf("read JSON %d bytes long and more than 64 deep", len(text))
		}
	}
	for _, text := range []string{`{} {}`, `{}]`, `{"a":1,}`, "\"\xff\"", ``} {
		if _, err := ParseJSON([]byte(text)); err == nil {
			t.Errorf("read %q", text)
		}
	}
}

func TestNumbersAreIntegersInRange(t *testing.T) {
	v, err := ParseJSON([]byte(`{"a":1,"b":1.0,"c":1e0,"d":-1,"e":2147483648,"f":9007199254740992,"g":9007199254740991,"h":1E2,"i":-0,"a":2}`))
	if err != nil {
		t.Fatal(err)
	}
	o := v.(Obj)
	// Said twice: the last value, in the first one's place.
	if n, ok := intIn(o, "a", 0, VersionMost); !ok || n != 2 || o[0].Key != "a" {
		t.Errorf("a: %d %v", n, ok)
	}
	for _, k := range []string{"b", "c", "d", "e", "f", "h", "i", "none"} {
		if n, ok := intIn(o, k, 0, VersionMost); ok {
			t.Errorf("%s read as %d", k, n)
		}
	}
	if _, ok := timeIn(o, "f"); ok {
		t.Error("a time past 2^53 - 1")
	}
	if n, ok := timeIn(o, "g"); !ok || n != TimeMost {
		t.Error("the largest time")
	}
	for _, k := range []string{"b", "c", "h"} {
		if _, ok := o.Count(k); ok {
			t.Errorf("%s counted", k)
		}
	}
}

func TestWhiteSpaceAndFormat(t *testing.T) {
	if cutText("\u0085 a \u3000", 9) != "a" || cutText("\ufeff", 9) != "\ufeff" || cutText(" ééé ", 2) != "éé" {
		t.Error("trimmed")
	}
	if !IsFormat(0x202e) || !IsFormat(0xfeff) || !IsFormat(0xe007f) || IsFormat('a') || IsFormat(0x2065) {
		t.Error("format characters")
	}
}

// A chat with no hub, to try what it does with what it hears.
func bareChat(me string, roster *Roster) *SpaceChat { return newChat(Space{}, "", me, "", roster) }

func msg(id, from, text string, at uint64) *Message {
	m := &Message{ID: id, From: from, Text: text, At: at}
	m.Raw = m.JSON()
	return m
}

func TestMessagesAreKeptInOrder(t *testing.T) {
	c := bareChat("me", FirstRoster("", KindText))
	c.take(msg("b", "x", "two", 2))
	c.take(msg("c", "x", "three", 3))
	c.take(msg("a", "x", "one", 1))
	c.take(msg("a2", "x", "one too", 1))
	if es := c.take(msg("a", "x", "again", 1)); len(es) != 0 {
		t.Error("taken twice")
	}
	var ids []string
	for _, m := range c.Messages() {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "a,a2,b,c" {
		t.Errorf("order %v", ids)
	}
}

func TestALaterCopyChangesNothing(t *testing.T) {
	c := bareChat("me", FirstRoster("", KindText))
	for _, id := range []string{"m1", "m2"} {
		c.take(msg(id, "writer", "words", 10))
	}
	if held := c.byID["m1"]; !held.edit("writer", false, wordsEdit{"edited words", 50, ""}) {
		t.Error("m1 not edited")
	}
	if m, _ := c.Message("m1"); m.Text != "edited words" || m.Edited != 50 {
		t.Errorf("m1: %+v", m)
	}
	// A history hands on the words as they are now.
	held := c.byID["m1"]
	if st := held.stored()[0]; !bytes.Contains(JSON(st), []byte(`"x":"edited words"`)) || !st.Has("ed") || !st.Has("f") {
		t.Errorf("stored: %s", JSON(st))
	}
	// A later copy, edited later, changes nothing: only an edit does.
	later := msg("m2", "writer", "later words", 10)
	later.Edited = 60
	if es := c.take(later); len(es) != 0 {
		t.Errorf("events %v", es)
	}
	if m, _ := c.Message("m2"); m.Text != "words" || m.Edited != 0 {
		t.Errorf("m2: %+v", m)
	}
}

// A signed message is changed only by what is signed too, and a history hands on its packets.
func TestASignedMessageIsChangedOnlyBySignedPackets(t *testing.T) {
	owner, _ := GenerateKeys()
	space := CreateSpace("Held", owner)
	writer, _ := GenerateKeys()
	c := newChat(space, space.ChatRoom(), "me", "", FirstRosterIn(space.Owner, KindText, space.ChatRoom()))
	say := func(from, text string) {
		sealed, err := Seal(space.Key(), []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		c.heard(from, sealed)
	}
	sign := func(kind string, fields Obj) string { return SignPacket(writer, c.room, kind, fields) }
	edit := sign("edit", Obj{{"id", "m1"}, {"x", "signed edit"}, {"ed", 20}})
	del := sign("del", Obj{{"id", "m1"}})
	first := sign("msg", Obj{{"id", "m1"}, {"x", "first words"}, {"at", 10}, {"n", "W"}})
	// Heard before the message they change, an edit and a deletion are passed over, as in the other libraries.
	say("hub", edit)
	say("hub", del)
	say("hub", first)
	if m, ok := c.Message("m1"); !ok || m.Text != "first words" || m.EditPacket != "" {
		t.Fatalf("m1, changed before it came: %+v", m)
	}
	say("hub", edit)
	say(writer.ID(), `{"t":"edit","id":"m1","x":"the relay's edit","ed":30}`)
	say(writer.ID(), `{"t":"del","id":"m1"}`)
	m, ok := c.Message("m1")
	if !ok || m.Text != "signed edit" || m.From != writer.ID() || !m.Signed || m.Packet != first || m.EditPacket != edit {
		t.Fatalf("m1: %+v", m)
	}
	st := c.byID["m1"].stored()
	if len(st) != 2 || st[0].Get("p") != first || st[1].Get("p") != edit || st[0].Has("sg") || st[0].Has("k") {
		t.Errorf("stored: %s", JSON(st))
	}
	// Handed on in a history by just anyone, both are read by their own signatures; a held message's words, changed in
	// the fields beside its packet or in an unsigned entry of the owner's, stay as they are.
	late := newChat(space, space.ChatRoom(), "late", "", FirstRosterIn(space.Owner, KindText, space.ChatRoom()))
	hist := func(entries ...any) {
		sealed, err := Seal(space.Key(), JSON(Obj{{"t", "hist"}, {"m", entries}}))
		if err != nil {
			t.Fatal(err)
		}
		late.heard(owner.ID(), sealed)
	}
	st[0].Set("x", "words beside the packet")
	hist(st[0], st[1])
	hist(Obj{{"id", "m1"}, {"x", "the answerer's words"}, {"at", 10}, {"ed", 99}, {"f", writer.ID()}})
	if m, ok := late.Message("m1"); !ok || m.Text != "signed edit" || m.Packet != first || m.EditPacket != edit || m.Edited != 20 {
		t.Errorf("caught up on %+v", m)
	}
	// Banned, the writer isn't heard through someone else.
	c.roster.Banned[writer.ID()] = true
	say("hub", sign("edit", Obj{{"id", "m1"}, {"x", "from the banned"}, {"ed", 40}}))
	if m, _ := c.Message("m1"); m.Text != "signed edit" {
		t.Errorf("a banned writer's edit taken: %q", m.Text)
	}
	c.roster.Banned = map[string]bool{}
	say("hub", del)
	if _, ok := c.Message("m1"); ok {
		t.Error("m1 shown after its writer deleted it")
	}
}

// A message nests no deeper than a history can carry: one as deep as may be, handed on, is read again.
func TestAMessageNestsNoDeeperThanAHistoryCanCarry(t *testing.T) {
	read := func(n int) (Message, bool) {
		j, err := ParseJSON([]byte(`{"id":"m1","x":"deep","at":1,"new":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}`))
		if err != nil {
			t.Fatal(err)
		}
		return MessageFromJSON(j.(Obj), "writer")
	}
	if _, ok := read(48); ok {
		t.Error("read a message 49 deep")
	}
	m, ok := read(47)
	if !ok {
		t.Fatal("a message 48 deep not read")
	}
	if _, err := ParseJSON(JSON(Obj{{"t", "hist"}, {"m", m.stored()}})); err != nil {
		t.Error("its history:", err)
	}
}

// A history says an edited message's words as they stand, in a card's line too.
func TestAHistorySaysTheWordsAsLastEdited(t *testing.T) {
	m := Message{ID: "m1", Text: "first", At: 1, From: "w", Embeds: []Embed{{Kind: "trade", Title: "BTC"}}}
	m.Raw = m.JSON()
	m.edit("w", false, wordsEdit{"second", 5, ""})
	st := m.stored()[0]
	if back, ok := MessageFromJSON(st, "w"); !ok || back.Text != "second" || back.Edited != 5 || st.Get("x") != "BTC\nsecond" {
		t.Errorf("%s", JSON(st))
	}
}

func TestHalfASurrogatePairIsNotJSON(t *testing.T) {
	for text, want := range map[string]bool{
		`"\ud83d\ude00"`: true, `"\uD83D\uDE00 \u00e9"`: true, `"\\ud800"`: true, `"\\\\udc00"`: true, `"\ufffd"`: true,
		`"\ud800"`: false, `"\udc00"`: false, `"\ud800\ud800"`: false, `"\ud83dx\ude00"`: false, `"\\\ud800"`: false,
		`{"\ud800":1}`: false, `"\ud83d\ude00\ude00"`: false, `"\ud800\`: false, `"\u12"`: false,
	} {
		if _, err := ParseJSON([]byte(text)); (err == nil) != want {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestBoundsOnWhatIsHeld(t *testing.T) {
	c := bareChat("me", FirstRoster("", KindText))
	for i := range waitingMost + 5 {
		w := msg("c"+itoa(int64(i)), "x", "comment", 2)
		w.Thread = "post" + itoa(int64(i%2))
		c.take(w)
	}
	if c.waitingCount != waitingMost {
		t.Errorf("%d waiting", c.waitingCount)
	}
	if es := c.take(msg("post0", "x", "the post", 1)); len(es) != 1+waitingMost/2 || es[0].(MessageEvent).Message.ID != "post0" {
		t.Errorf("%d events", len(es))
	}
	if c.waitingCount != waitingMost/2 {
		t.Errorf("%d waiting after", c.waitingCount)
	}
	under := msg("under", "x", "under a comment", 3)
	under.Thread = "c0"
	if es := c.take(under); len(es) != 0 {
		t.Error("a thread hung from a comment")
	}
	var out heardOutcome
	for i := range PresentMost + 5 {
		c.read(Obj{{"t", "hi"}, {"n", strings.Repeat("n", 100)}}, "", "p"+itoa(int64(i)), &out)
	}
	if p := c.People(); len(p) != PresentMost || len(p[0].Name) != NameMost {
		t.Errorf("%d people", len(p))
	}
	for range 5 {
		c.read(Obj{{"t", "sync?"}, {"since", 0}}, "", "asker", &out)
	}
	if n := len(c.answered["asker"]); n != answersMost {
		t.Errorf("answered %d times", n)
	}
	if es := c.take(msg("ahead", "x", "from the future", nowMs()+aheadMost+60_000)); len(es) != 0 {
		t.Error("dated far ahead")
	}
}

func TestOnlyWordsAreEditable(t *testing.T) {
	m := msg("p", "x", "a poll", 1)
	m.Raw.Set("pl", Obj{})
	if m.Editable() || !msg("w", "x", "words", 1).Editable() {
		t.Error("editable")
	}
}

func TestMessageFromJSON(t *testing.T) {
	j, _ := ParseJSON([]byte(`{"t":"msg","id":"0011","x":"  hi  ","at":5,"n":" Ann ","rp":{"id":"r"},"th":"0011"}`))
	m, ok := MessageFromJSON(j.(Obj), "f")
	if !ok || m.Text != "hi" || m.Name != "Ann" || m.ReplyTo != "r" || m.Thread != "" || m.At != 5 {
		t.Errorf("%+v", m)
	}
	j, _ = ParseJSON([]byte(`{"id":"1","x":"   ","at":5}`))
	if _, ok := MessageFromJSON(j.(Obj), "f"); ok {
		t.Error("read a message of nothing")
	}
	j, _ = ParseJSON([]byte(`{"id":"1","x":"","w":"a caption","at":5,"st":"wave"}`))
	if m, ok := MessageFromJSON(j.(Obj), "f"); !ok || m.Text != "a caption" {
		t.Errorf("sticker %+v", m)
	}
	long := strings.Repeat("é", 4100)
	j, _ = ParseJSON(JSON(Obj{{"id", "1"}, {"x", long}, {"at", 1}}))
	if m, _ := MessageFromJSON(j.(Obj), "f"); len([]rune(m.Text)) != 4000 {
		t.Errorf("cut to %d", len([]rune(m.Text)))
	}
}

// A history's writers are held to the roster as a live message's writer is: whoever answers a newcomer's catching up
// can't slip in words from someone banned, or a post where only leaders post.
func TestAHistoryIsHeldToTheRoster(t *testing.T) {
	owner, _ := GenerateKeys()
	space := CreateSpace("Held", owner)
	r := FirstRoster(owner.PublicHex(), KindText)
	r.Banned["bad"] = true
	c := newChat(space, space.ChatRoom(), "me", "", r)
	hist := Obj{{"t", "hist"}, {"to", "me"}, {"m", []any{
		Obj{{"id", "aaaaaaaaaaaaaaaa"}, {"x", "from the banned"}, {"at", uint64(1)}, {"f", "bad"}},
		Obj{{"id", "bbbbbbbbbbbbbbbb"}, {"x", "from a member"}, {"at", uint64(2)}, {"f", "member"}},
		Obj{{"id", "cccccccccccccccc"}, {"x", "from the owner"}, {"at", uint64(3)}, {"f", owner.ID()}},
	}}}
	sealed, err := Seal(space.Key(), JSON(hist))
	if err != nil {
		t.Fatal(err)
	}
	// Unsigned words are believed only as the answerer's own, whoever the answerer is, and held to the roster too.
	c.heard("answerer", sealed)
	if n := len(c.Messages()); n != 0 {
		t.Errorf("%d unsigned messages taken from just anyone's history", n)
	}
	c.heard(owner.ID(), sealed)
	if got := c.Messages(); len(got) != 1 || got[0].ID != "cccccccccccccccc" {
		t.Errorf("not the answerer's own words alone: %+v", got)
	}
}

const feedRoom = "abababababababababababababababab"

func nextBy(t *testing.T, r *Roster, signer *Keys) *Roster {
	t.Helper()
	n, err := r.NextBy(signer.ID())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFormTwoIsGoodInItsOwnSpaceAlone(t *testing.T) {
	owner, _ := GenerateKeys()
	o := owner.PublicHex()
	s := nextBy(t, FirstRosterIn(o, KindText, feedRoom), owner).SignedBy(owner)
	if s.Epoch != 1 || s.Version != 1 || !s.TrustedIn(o, feedRoom) {
		t.Errorf("epoch %d version %d", s.Epoch, s.Version)
	}
	if s.TrustedIn(o, strings.Repeat("cd", 16)) || s.TrustedFor(o) {
		t.Error("believed elsewhere")
	}
	j, _ := ParseJSON(JSON(s.JSON()))
	if back := RosterFromJSON(j); back == nil || !back.TrustedIn(o, feedRoom) {
		t.Error("read back")
	}
	if !bytes.HasPrefix(s.SignedBytes(), []byte("ghost-hangout roster v2|")) {
		t.Error("signed bytes")
	}
}

func TestAGrantInFormTwoNamesItsSpace(t *testing.T) {
	owner, _ := GenerateKeys()
	admin, _ := GenerateKeys()
	o := owner.PublicHex()
	lobby := nextBy(t, FirstRosterIn(o, KindText, strings.Repeat("cd", 16)), owner)
	lobby.GrantAdmin(owner, admin.ID())
	lobby = lobby.SignedBy(owner)
	if !lobby.CanManage(admin.ID()) {
		t.Error("granted")
	}
	// The lobby's grant carried into a roster the admin signs for the feed is not believed there.
	feed := FirstRosterIn(o, KindText, feedRoom).Next()
	feed.Assigned[admin.ID()] = RoleAdmin
	feed.AdminGrants[admin.ID()] = lobby.AdminGrants[admin.ID()]
	feed.Version = 1000
	if feed.SignedBy(admin).TrustedIn(o, feedRoom) {
		t.Error("another space's grant believed")
	}
}

func TestTheOwnerAlwaysWins(t *testing.T) {
	owner, _ := GenerateKeys()
	admin, _ := GenerateKeys()
	o := owner.PublicHex()
	r := nextBy(t, FirstRosterIn(o, KindText, feedRoom), owner)
	r.GrantAdmin(owner, admin.ID())
	r = r.SignedBy(owner)
	// An admin jumps to the ceiling: believed, and nothing an admin signs can follow it.
	frozen := nextBy(t, r, admin)
	frozen.Version = VersionMost
	frozen = frozen.SignedBy(admin)
	if !frozen.TrustedIn(o, feedRoom) || !frozen.NewerThan(r) {
		t.Error("the admin's")
	}
	if _, err := frozen.NextBy(admin.ID()); err == nil || frozen.Next().Version != VersionMost {
		t.Error("past the ceiling")
	}
	// The owner's next starts a new epoch, which replaces it; the admin's frozen roster said again does not.
	back := nextBy(t, frozen, owner).SignedBy(owner)
	if back.Epoch != 2 || back.Version != 1 || !back.TrustedIn(o, feedRoom) || !back.NewerThan(frozen) || frozen.NewerThan(back) {
		t.Errorf("the owner's: epoch %d version %d", back.Epoch, back.Version)
	}
	// An admin can't start an epoch of their own.
	own := nextBy(t, back, admin)
	own.Epoch = 3
	if own.SignedBy(admin).TrustedIn(o, feedRoom) {
		t.Error("an admin's epoch believed")
	}
}

func TestFormOneNeverReplacesASignedFormTwo(t *testing.T) {
	owner, _ := GenerateKeys()
	o := owner.PublicHex()
	first := FirstRosterIn(o, KindText, feedRoom)
	two := nextBy(t, first, owner).SignedBy(owner)
	one := FirstRoster(o, KindText)
	one.Version = 50
	one = one.SignedBy(owner)
	// Over an unsigned first roster of form 2 (a space's start), the app's form 1 is taken.
	if !one.TrustedIn(o, feedRoom) || one.NewerThan(two) || !one.NewerThan(first) {
		t.Error("form 1 beside form 2")
	}
}

func TestARosterIsReadStrictly(t *testing.T) {
	owner, _ := GenerateKeys()
	good := string(JSON(nextBy(t, FirstRosterIn(owner.PublicHex(), KindText, feedRoom), owner).SignedBy(owner).JSON()))
	read := func(text string) bool {
		j, err := ParseJSON([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return RosterFromJSON(j) != nil
	}
	if !read(good) {
		t.Fatal("not read")
	}
	for _, c := range [][2]string{
		{`"v":1`, `"v":1.0`}, {`"v":1`, `"v":2147483648`}, {`"v":1`, `"v":-1`}, {`"e":1`, `"e":-1`}, {`"e":1`, `"e":0`},
		{`"r":10`, `"r":10.5`}, {`"r":10`, `"r":2147483648`}, {`"b":[]`, `"b":["Not an id"]`}, {`"b":[]`, `"b":null`},
		{`"a":{}`, `"a":{"` + feedRoom + `":1}`}, {`"g":{}`, `"g":{"x":""}`}, {`"sv":2`, `"sv":3`}, {`"sv":2,`, ``},
		{`"n":"member"`, `"n":1`}, {`"rm":"ab`, `"rm":"AB`}, {`"o":"0`, `"o":"x`}, {`"roles":[`, `"roles":[{},`},
	} {
		bent := strings.Replace(good, c[0], c[1], 1)
		if bent == good || read(bent) {
			t.Errorf("read with %s for %s", c[1], c[0])
		}
	}
}

// A signed message grows when its packet is written in a history: one too big for a packet of the hub's, which closes
// whoever sends it, is left out.
func TestWhatIsTooBigToHandOnIsLeftOut(t *testing.T) {
	keys, _ := GenerateKeys()
	packet := SignPacket(keys, strings.Repeat("ab", 16), "msg", Obj{{"id", "m1"}, {"x", strings.Repeat(`"`, 20_000)}, {"at", 1}})
	if len(packet) > MessageMost {
		t.Fatal("it was said all the same")
	}
	m := &Message{ID: "m1", From: keys.ID(), Text: "x", At: 1, Signed: true, Packet: packet}
	if st := m.stored(); len(st) != 0 {
		t.Errorf("handed on: %d bytes", len(JSON(st[0])))
	}
	m.Packet = "P"
	if st := m.stored(); len(st) != 1 {
		t.Errorf("%d entries of a small one", len(st))
	}
}

func TestTheSenderWithTheMostRefusalsLosesTheirOldest(t *testing.T) {
	var r refusals
	r.add("mod", refusal{"mod", "real", false})
	// A few senders, each under as many keys as they like.
	for i := range refusedMost * 2 {
		r.add(string("xyz"[i%3]), refusal{fmt.Sprint("key", i), "post", false})
	}
	r.add("mod", refusal{"mod", "real", true})
	r.add("mod", refusal{"mod", "real", false})
	if r.size != refusedMost {
		t.Fatalf("%d kept", r.size)
	}
	all := map[refusal]bool{}
	r.judge(func(f refusal) bool { all[f] = true; return true })
	if len(all) != refusedMost || !all[refusal{"mod", "real", true}] || all[refusal{"mod", "real", false}] {
		t.Fatalf("%d kept, the real one: %v", len(all), all[refusal{"mod", "real", true}])
	}
	if !all[refusal{fmt.Sprint("key", refusedMost*2-1), "post", false}] || all[refusal{"key0", "post", false}] || r.size != 0 {
		t.Fatal("not the newest of the others'")
	}
}
