package uplink

// Every library reproduces ../vectors/core.json, written by the Rust core and checked against the app's own code.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

type vectors struct {
	Keys []struct {
		Scalar, Public, ID string
	}
	ConversationKey string `json:"conversation_key"`
	Derive          []struct {
		Key, Label, Out string
	}
	Signature struct {
		Key, Message, Sig string
	}
	SignIn struct {
		Nonce     string
		V1Message string `json:"v1_message"`
		V2Host    string `json:"v2_host"`
		V2Message string `json:"v2_message"`
	} `json:"sign_in"`
	Space struct {
		Seed, Name, Owner, Kind, Link, Room, Token, Key string
		ChatRoom                                        string `json:"chat_room"`
		ChatToken                                       string `json:"chat_token"`
		ReadOnlyRoom                                    string `json:"read_only_room"`
		ReadOnlyBase                                    string `json:"read_only_base"`
	}
	Seal struct {
		Key, Nonce, Clear, Sealed string
	}
	Roster struct {
		Owner  string
		JSON   json.RawMessage
		Signed string
	}
}

func load(t *testing.T) vectors {
	t.Helper()
	b, err := os.ReadFile("../vectors/core.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func keysOfHex(t *testing.T, s string) *Keys {
	t.Helper()
	k, err := KeysFromHex(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestVectorKeys(t *testing.T) {
	for _, k := range load(t).Keys {
		keys := keysOfHex(t, k.Scalar)
		if keys.PublicHex() != k.Public || keys.ID() != k.ID {
			t.Errorf("keys of %s: %s %s", k.Scalar, keys.PublicHex(), keys.ID())
		}
		if keys.ScalarHex() != k.Scalar {
			t.Errorf("scalar back: %s", keys.ScalarHex())
		}
	}
}

func TestVectorConversationKey(t *testing.T) {
	v := load(t)
	a, b := keysOfHex(t, v.Keys[0].Scalar), keysOfHex(t, v.Keys[1].Scalar)
	for _, pair := range [][2]*Keys{{a, b}, {b, a}} {
		k, err := ConversationKey(pair[0], pair[1].Public())
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(k) != v.ConversationKey {
			t.Errorf("conversation key %x", k)
		}
	}
}

func TestVectorDerive(t *testing.T) {
	for _, d := range load(t).Derive {
		if got := hex.EncodeToString(Derive(unhex(t, d.Key), d.Label)); got != d.Out {
			t.Errorf("derive %q: %s", d.Label, got)
		}
	}
}

func TestVectorSignature(t *testing.T) {
	v := load(t)
	s := v.Signature
	var keys *Keys
	for _, k := range v.Keys {
		if k.Public == s.Key {
			keys = keysOfHex(t, k.Scalar)
		}
	}
	if keys == nil {
		t.Fatal("no key for the signature")
	}
	if got := hex.EncodeToString(keys.Sign(unhex(t, s.Message))); got != s.Sig {
		t.Errorf("RFC 6979: not the same signature: %s", got)
	}
	if !Verify(unhex(t, s.Key), unhex(t, s.Message), unhex(t, s.Sig)) {
		t.Error("the vector doesn't verify")
	}
	if Verify(unhex(t, s.Key), []byte("another message"), unhex(t, s.Sig)) {
		t.Error("verified another message")
	}
}

func TestVectorSignIn(t *testing.T) {
	v := load(t).SignIn
	n := unhex(t, v.Nonce)
	if got := hex.EncodeToString(SignInMessage(n, "")); got != v.V1Message {
		t.Errorf("v1: %s", got)
	}
	if got := hex.EncodeToString(SignInMessage(n, v.V2Host)); got != v.V2Message {
		t.Errorf("v2: %s", got)
	}
}

func TestVectorSpace(t *testing.T) {
	s := load(t).Space
	space := Space{Seed: s.Seed, Name: s.Name, Owner: s.Owner, Kind: SpaceKindOf(s.Kind)}
	for _, c := range [][3]string{
		{"link", space.Link(), s.Link},
		{"room", space.Room(), s.Room},
		{"token", space.Token(), s.Token},
		{"key", hex.EncodeToString(space.Key()), s.Key},
		{"chat room", space.ChatRoom(), s.ChatRoom},
		{"chat token", space.ChatToken(), s.ChatToken},
	} {
		if c[1] != c[2] {
			t.Errorf("%s: %s, not %s", c[0], c[1], c[2])
		}
	}
	ro := space.ReadOnlyRoom()
	if ro == nil || ro.Room != s.ReadOnlyRoom || ro.Base != s.ReadOnlyBase {
		t.Errorf("read-only room: %+v", ro)
	}
	for _, link := range []string{s.Link, s.Link[strings.Index(s.Link, "#")+1:]} {
		if back, err := SpaceFromLink(link); err != nil || back != space {
			t.Errorf("from %s: %+v %v", link, back, err)
		}
	}
	away := space.OnRelay("Relay.Example.com")
	if back, err := SpaceFromLink(away.Link()); err != nil || back != away || back.Relay != "relay.example.com" {
		t.Errorf("on a relay: %+v %v", back, err)
	}
	if _, err := SpaceFromLink("https://satellite.im/join/#nope"); err == nil {
		t.Error("read a link that isn't one")
	}
}

func TestVectorSeal(t *testing.T) {
	s := load(t).Seal
	key := unhex(t, s.Key)
	sealed := SealWithNonce(key, unhex(t, s.Nonce), []byte(s.Clear))
	if hex.EncodeToString(sealed) != s.Sealed {
		t.Errorf("sealed %x", sealed)
	}
	if got := Open(key, sealed); string(got) != s.Clear {
		t.Errorf("opened %q", got)
	}
	bent := bytes.Clone(sealed)
	bent[20] ^= 1
	if Open(key, bent) != nil {
		t.Error("opened what was bent")
	}
}

func TestVectorRoster(t *testing.T) {
	v := load(t)
	j, err := ParseJSON(v.Roster.JSON)
	if err != nil {
		t.Fatal(err)
	}
	r := RosterFromJSON(j)
	if r == nil {
		t.Fatal("not read")
	}
	if got := string(r.SignedBytes()); got != v.Roster.Signed {
		t.Errorf("signed bytes:\n%s\n%s", got, v.Roster.Signed)
	}
	if !r.TrustedFor(v.Roster.Owner) {
		t.Error("not believed")
	}
	var want, back any
	_ = json.Unmarshal(v.Roster.JSON, &want)
	_ = json.Unmarshal(JSON(r.JSON()), &back)
	if !reflect.DeepEqual(want, back) {
		t.Errorf("written back:\n%s\n%s", JSON(r.JSON()), v.Roster.JSON)
	}
	again := RosterFromJSON(j)
	again.Sig = ""
	wantSig, _ := j.(Obj).Str("s")
	if got := again.SignedBy(keysOfHex(t, v.Keys[0].Scalar)).Sig; got != wantSig {
		t.Errorf("RFC 6979: not the same signature: %s", got)
	}
}

func TestVectorEmbeds(t *testing.T) {
	b, err := os.ReadFile("../vectors/core.json")
	if err != nil {
		t.Fatal(err)
	}
	all, err := ParseJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	ev := all.(Obj).Get("embeds").(Obj)
	asJSON := func(es []Embed) string {
		l := make([]any, len(es))
		for i, e := range es {
			l[i] = e.JSON()
		}
		return string(JSON(l))
	}
	for i, c := range ev.Get("cases").([]any) {
		c := c.(Obj)
		if got, want := asJSON(EmbedsFromJSON(c.Get("em"))), string(JSON(c.Get("read"))); got != want {
			t.Errorf("case %d:\n got %s\nwant %s", i, got, want)
		}
	}
	for i, c := range ev.Get("messages").([]any) {
		c := c.(Obj)
		j := c.Get("json").(Obj)
		m, ok := MessageFromJSON(j, "someone")
		if !ok {
			t.Fatalf("message %d not read", i)
		}
		if text, _ := c.Str("text"); m.Text != text {
			t.Errorf("message %d: text %q, want %q", i, m.Text, text)
		}
		if got, want := asJSON(m.Embeds), string(JSON(j.Get("em"))); got != want {
			t.Errorf("message %d embeds:\n got %s\nwant %s", i, got, want)
		}
		if got, want := string(JSON(m.JSON())), string(JSON(j)); got != want {
			t.Errorf("message %d written:\n got %s\nwant %s", i, got, want)
		}
	}
}

func TestEmbedCheck(t *testing.T) {
	ok := Embed{Kind: "trade", Title: "BTC long", Link: "https://x.example/t/1", Fields: []EmbedField{{"Entry", "1"}},
		Actions: []EmbedAction{{Label: "Open", ID: "open"}}, Data: map[string]any{"trade": "1"}}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Embed{
		{Kind: "Trade", Title: "x"},
		{Kind: "trade"},
		{Kind: "trade", Title: "x", Link: "http://x.example"},
		{Kind: "trade", Title: "x", Link: "tradeapp://t/1"},
		{Kind: "trade", Title: "x", Color: "green"},
		{Kind: "trade", Title: "x", Actions: []EmbedAction{{Label: "Open"}}},
		{Kind: "trade", Title: "x", Data: []any{1}},
		{Kind: "trade", Title: "x", Data: map[string]any{"a": strings.Repeat("x", EmbedDataMost)}},
	} {
		if bad.Check() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}

func TestVectorComment(t *testing.T) {
	b, err := os.ReadFile("../vectors/core.json")
	if err != nil {
		t.Fatal(err)
	}
	all, err := ParseJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	c := all.(Obj).Get("comment").(Obj)
	r := RosterFromJSON(c.Get("json"))
	if r == nil {
		t.Fatal("not read")
	}
	signed, _ := c.Str("signed")
	if got := string(r.SignedBytes()); got != signed {
		t.Errorf("signed bytes:\n%s\n%s", got, signed)
	}
	if owner, _ := c.Str("owner"); !r.TrustedFor(owner) {
		t.Error("not believed")
	}
	if got, want := string(JSON(r.JSON())), string(JSON(c.Get("json"))); got != want {
		t.Errorf("written back:\n%s\n%s", got, want)
	}
	for _, x := range c.Get("can").([]any) {
		x := x.(Obj)
		id, _ := x.Str("id")
		if got := r.Can(id, PermChat); got != (x.Get("chat") == true) {
			t.Errorf("chat %s: %v", id, got)
		}
		if got := r.Can(id, PermComment); got != (x.Get("comment") == true) {
			t.Errorf("comment %s: %v", id, got)
		}
	}
	for i, x := range c.Get("messages").([]any) {
		x := x.(Obj)
		from, _ := x.Str("from")
		m, ok := MessageFromJSON(x.Get("json").(Obj), from)
		if !ok {
			t.Fatalf("message %d not read", i)
		}
		if got := r.Can(from, PermToWrite(m.Thread != "")); got != (x.Get("taken") == true) {
			t.Errorf("message %d from %s: taken %v", i, from, got)
		}
	}
	for _, kind := range []SpaceKind{KindVoice, KindText, KindFiles} {
		for _, role := range DefaultRoles(kind) {
			if role.Perms[PermComment] {
				t.Errorf("%s's %s names comment", kind, role.ID)
			}
		}
	}
}
