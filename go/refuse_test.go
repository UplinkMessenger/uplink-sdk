package uplink

// Every library refuses what is in ../vectors/refuse.json: keys, points, signatures and sealed packets that are not
// what they should be. One wrong answer here is two libraries reading one input two ways.

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestWhatMustBeRefusedIs(t *testing.T) {
	raw, err := os.ReadFile("../vectors/refuse.json")
	if err != nil {
		t.Fatal(err)
	}
	type c = map[string]string
	var v struct {
		Scalar      string
		HexScalar   []c `json:"hex_scalar"`
		ScalarBytes []c `json:"scalar_bytes"`
		Agree       []c
		Verify      []c
		Open        []c
		SignedRoom  string `json:"signed_room"`
		Signed      []c
		RoleReads   []struct {
			What, JSON string
			Reads      bool
		} `json:"role_reads"`
		RosterOrder struct {
			Owner, Room string
			Believed    c
			NotBelieved c `json:"not_believed"`
			Takes       []struct {
				Held, Next string
				Takes      bool
			}
		} `json:"roster_order"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	hx := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	mine, err := KeysFromHex(v.Scalar)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.HexScalar {
		if _, err := KeysFromHex(c["in"]); err == nil {
			t.Error("hex_scalar", c["what"])
		}
	}
	for _, c := range v.ScalarBytes {
		if _, err := KeysFromScalar(hx(c["hex"])); err == nil {
			t.Error("scalar_bytes", c["what"])
		}
	}
	for _, c := range v.Agree {
		if _, err := mine.Agree(hx(c["pub"])); err == nil {
			t.Error("agree", c["what"])
		}
	}
	for _, c := range v.Verify {
		if Verify(hx(c["key"]), hx(c["msg"]), hx(c["sig"])) {
			t.Error("verify", c["what"])
		}
	}
	for _, c := range v.Signed {
		if _, _, ok := OpenSigned(c["clear"], c["kind"], v.SignedRoom); ok {
			t.Error("signed", c["what"])
		}
	}
	for _, c := range v.RoleReads {
		j, err := ParseJSON([]byte(c.JSON))
		if err != nil {
			t.Fatal(c.What, err)
		}
		if _, ok := RoleFromJSON(j); ok != c.Reads {
			t.Error("role", c.What, ok)
		}
	}
	// An admin taken away doesn't come back.
	o := v.RosterOrder
	roster := func(text string) *Roster {
		j, err := ParseJSON([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return RosterFromJSON(j)
	}
	for name, text := range o.Believed {
		if !roster(text).TrustedIn(o.Owner, o.Room) {
			t.Error("not believed:", name)
		}
	}
	for name, text := range o.NotBelieved {
		if roster(text).TrustedIn(o.Owner, o.Room) {
			t.Error("believed:", name)
		}
	}
	for _, c := range o.Takes {
		if got := roster(o.Believed[c.Next]).Replaces(roster(o.Believed[c.Held])); got != c.Takes {
			t.Errorf("%s, then %s: %v", c.Held, c.Next, got)
		}
	}
	for _, c := range v.Open {
		if Open(hx(c["key"]), hx(c["sealed"])) != nil {
			t.Error("open", c["what"])
		}
	}
}
