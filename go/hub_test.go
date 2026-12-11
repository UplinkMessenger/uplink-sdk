package uplink

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestTheHostKeepsItsPortWhereItIsNotTheSchemesOwn(t *testing.T) {
	for in, want := range map[string]string{
		"wss://Satellite.IM/hub":     "satellite.im",
		"wss://satellite.im:443/hub": "satellite.im",
		"wss://satellite.im:80/hub":  "satellite.im:80",
		"ws://h:443/hub":             "h:443",
		"ws://h:80/hub":              "h",
		"ws://127.0.0.1:8787/hub":    "127.0.0.1:8787",
		"ws://[::1]:8787/hub":        "[::1]:8787",
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := HostOf(u); got != want {
			t.Errorf("%s: %s, not %s", in, got, want)
		}
	}
	keys, _ := GenerateKeys()
	_, err := Connect(context.Background(), "wss://"+strings.Repeat("a.", 140)+"/hub", keys, "t")
	if err == nil || !strings.Contains(err.Error(), "255") {
		t.Errorf("a long host: %v", err)
	}
}

func TestPlainWSIsForThisMachine(t *testing.T) {
	for in, want := range map[string]bool{
		"ws://localhost:1/": true, "ws://LOCALHOST./": true, "ws://dev.localhost/": true, "ws://127.3.2.1/": true,
		"ws://[::1]/": true, "ws://relay.example/": false, "ws://127.0.0.1.example/": false, "ws://notlocalhost/": false,
		"ws://192.168.1.2/": false, "ws://[::ffff:127.0.0.1]/": false, "ws:///hub": false,
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := isLocal(u); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
	keys, _ := GenerateKeys()
	for _, u := range []string{"ws://relay.example/hub", "http://relay.example/hub", "WS://relay.example/hub"} {
		if _, err := Connect(context.Background(), u, keys, "t"); err == nil || !strings.Contains(err.Error(), "ws://") {
			t.Errorf("%s: %v", u, err)
		}
	}
}

// A hub that says hello and then ok to whatever signs in.
func fakeHub(t *testing.T, hello string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText, []byte(hello))
		if _, _, err := c.Read(r.Context()); err != nil {
			return
		}
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"ok":true}`))
		_, _, _ = c.Read(r.Context())
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http")
}

func TestAHubIsHeldToItsHello(t *testing.T) {
	keys, _ := GenerateKeys()
	nonce := strings.Repeat("ab", 16)
	v1 := fakeHub(t, `{"hello":"`+nonce+`"}`)
	if _, err := Connect(context.Background(), v1, keys, "t"); !errors.Is(err, ErrRefused) {
		t.Errorf("a hub with only v1: %v", err)
	}
	h, err := ConnectWith(context.Background(), v1, keys, "t", ConnectOptions{AllowV1: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = h.Close()
	short := fakeHub(t, `{"hello":"`+nonce[2:]+`","v2":true}`)
	if _, err := Connect(context.Background(), short, keys, "t"); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Errorf("a number of 15 bytes: %v", err)
	}
	if h, err = Connect(context.Background(), fakeHub(t, `{"hello":"`+nonce+`","v2":true}`), keys, "t"); err != nil {
		t.Fatal(err)
	}
	_ = h.Close()
}

func TestAHubThatPointsElsewhereIsNotFollowed(t *testing.T) {
	keys, _ := GenerateKeys()
	there := fakeHub(t, `{"hello":"`+strings.Repeat("ab", 16)+`","v2":true}`)
	s := httptest.NewServer(http.RedirectHandler("http"+strings.TrimPrefix(there, "ws"), http.StatusFound))
	defer s.Close()
	if _, err := Connect(context.Background(), "ws"+strings.TrimPrefix(s.URL, "http"), keys, "t"); err == nil {
		t.Error("followed to another hub")
	}
}
