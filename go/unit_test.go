package uplink

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestSealsAndOpens(t *testing.T) {
	key := RandomBytes(32)
	sealed := Seal(key, []byte("hello"))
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

// A chat with no hub, to try what it does with what it hears.
func bareChat(me string, roster *Roster) *SpaceChat {
	return &SpaceChat{me: me, roster: roster, byID: map[string]*Message{}, present: map[string]Person{},
		pendingEdits: map[string]pendingEdit{}, pendingDeletes: map[string]string{}, held: map[string]*Message{},
		approvals: map[string][]*AutomodApproval{}}
}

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

func TestAnEditOrDeletionBeforeItsMessageWaitsForIt(t *testing.T) {
	c := bareChat("me", FirstRoster("", KindText))
	c.pendingEdits["m1"] = pendingEdit{"writer", "edited words", 50}
	c.pendingEdits["m2"] = pendingEdit{"someone else", "not theirs", 50}
	c.pendingDeletes["m3"] = "writer"
	c.pendingDeletes["m4"] = "someone else"
	for _, id := range []string{"m1", "m2", "m3", "m4"} {
		c.take(msg(id, "writer", "words", 10))
	}
	if m, _ := c.Message("m1"); m.Text != "edited words" || m.Edited != 50 {
		t.Errorf("m1: %+v", m)
	}
	if m, _ := c.Message("m2"); m.Text != "words" {
		t.Errorf("m2 edited by someone else: %+v", m)
	}
	if _, ok := c.Message("m3"); ok {
		t.Error("m3 shown after its writer deleted it")
	}
	if _, ok := c.Message("m4"); !ok {
		t.Error("m4 deleted by someone who may not")
	}
	// A history hands on the words as they are now.
	held := c.byID["m1"]
	if st := held.stored(); !bytes.Contains(JSON(st), []byte(`"x":"edited words"`)) || !st.Has("ed") || !st.Has("f") {
		t.Errorf("stored: %s", JSON(st))
	}
	// A later copy, edited later, brings its words.
	later := msg("m2", "writer", "later words", 10)
	later.Edited = 60
	if es := c.take(later); len(es) != 1 {
		t.Errorf("events %v", es)
	}
	if m, _ := c.Message("m2"); m.Text != "later words" {
		t.Errorf("m2: %+v", m)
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
	r := FirstRoster(owner.ID(), KindText)
	r.Banned["bad"] = true
	c := bareChat("me", r)
	c.space = space
	hist := Obj{{"t", "hist"}, {"to", "me"}, {"m", []any{
		Obj{{"id", "aaaaaaaaaaaaaaaa"}, {"x", "from the banned"}, {"at", uint64(1)}, {"f", "bad"}},
		Obj{{"id", "bbbbbbbbbbbbbbbb"}, {"x", "from a member"}, {"at", uint64(2)}, {"f", "member"}},
	}}}
	c.heard("answerer", Seal(space.Key(), JSON(hist)))
	if _, ok := c.Message("aaaaaaaaaaaaaaaa"); ok {
		t.Error("a banned writer's words taken from a history")
	}
	if _, ok := c.Message("bbbbbbbbbbbbbbbb"); !ok {
		t.Error("a member's words not taken from a history")
	}
}
