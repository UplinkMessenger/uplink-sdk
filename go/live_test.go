package uplink

// Against a real relay: UPLINK_TEST_HUB=ws://127.0.0.1:8787/hub go test ./... Skipped without it.
// A relay of your own for it: dart run bin/relay.dart --port 8787 in github.com/UplinkMessenger/uplink-relay.

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

func liveHub(t *testing.T) string {
	t.Helper()
	url := os.Getenv("UPLINK_TEST_HUB")
	if url == "" {
		t.Skip("UPLINK_TEST_HUB is not set")
	}
	return url
}

func connect(t *testing.T, url string, keys *Keys) *Hub {
	t.Helper()
	if keys == nil {
		var err error
		if keys, err = GenerateKeys(); err != nil {
			t.Fatal(err)
		}
	}
	h, err := Connect(context.Background(), url, keys, "sdk-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func openChat(t *testing.T, h *Hub, s Space, name string) *SpaceChat {
	t.Helper()
	c, err := OpenChat(context.Background(), h, s, name)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func said(text string) func(ChatEvent) bool {
	return func(e ChatEvent) bool {
		m, ok := e.(MessageEvent)
		return ok && m.Message.Text == text
	}
}

func within(d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	_ = cancel // ends with the deadline
	return ctx
}

func texts(c *SpaceChat) []string {
	var out []string
	for _, m := range c.Messages() {
		out = append(out, m.Text)
	}
	return out
}

func TestLiveTwoInstallsTalkALatecomerCatchesUpABanHolds(t *testing.T) {
	url := liveHub(t)
	owner, _ := GenerateKeys()
	space := CreateSpace("Global chat", owner)

	a := connect(t, url, owner)
	chatA := openChat(t, a, space, "Platform")
	b := connect(t, url, nil)
	fromLink, err := SpaceFromLink(space.Link())
	if err != nil {
		t.Fatal(err)
	}
	chatB := openChat(t, b, fromLink, "Guest")

	heardA := chatB.Expect(said("hello from the platform"))
	if _, err := chatA.Send("hello from the platform"); err != nil {
		t.Fatal(err)
	}
	if _, err := heardA(within(5 * time.Second)); err != nil {
		t.Fatal("b didn't hear a:", err)
	}
	heardB := chatA.Expect(said("hello back"))
	sent, err := chatB.Send("hello back")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := heardB(within(5 * time.Second)); err != nil {
		t.Fatal("a didn't hear b:", err)
	}

	// b takes a name: a is told, and b's messages carry it.
	told := chatA.Expect(func(e ChatEvent) bool {
		x, ok := e.(HelloEvent)
		return ok && x.Person.ID == b.ID() && x.Person.Name == "Guest Two"
	})
	chatB.Rename(" Guest Two ")
	if chatB.Name() != "Guest Two" {
		t.Fatalf("name %q", chatB.Name())
	}
	if _, err := told(within(5 * time.Second)); err != nil {
		t.Fatal("a didn't hear the new name:", err)
	}
	named := chatA.Expect(func(e ChatEvent) bool { x, ok := e.(MessageEvent); return ok && x.Message.Name == "Guest Two" })
	if _, err := chatB.Send("named now"); err != nil {
		t.Fatal(err)
	}
	if _, err := named(within(5 * time.Second)); err != nil {
		t.Fatal("a didn't hear the named message:", err)
	}

	// An edit, heard.
	edited := chatA.Expect(func(e ChatEvent) bool { x, ok := e.(EditedEvent); return ok && x.ID == sent.ID })
	if err := chatB.Edit(sent.ID, "hello back, edited"); err != nil {
		t.Fatal(err)
	}
	if _, err := edited(within(5 * time.Second)); err != nil {
		t.Fatal("a didn't hear the edit:", err)
	}

	// Someone who comes later is handed what the hub kept, edits and all.
	c := connect(t, url, nil)
	chatC := openChat(t, c, space, "Late")
	time.Sleep(1500 * time.Millisecond)
	got := texts(chatC)
	if !slices.Contains(got, "hello from the platform") || !slices.Contains(got, "hello back, edited") {
		t.Fatalf("c caught up on %q", got)
	}

	// The owner bans b: everyone stops hearing b.
	removed := chatB.Expect(func(e ChatEvent) bool { _, ok := e.(RemovedEvent); return ok })
	if err := chatA.Ban(b.ID()); err != nil {
		t.Fatal(err)
	}
	if e, err := removed(within(5 * time.Second)); err != nil || !e.(RemovedEvent).Banned {
		t.Fatalf("b wasn't put out: %v %v", e, err)
	}
	time.Sleep(800 * time.Millisecond)
	if !chatC.Roster().Banned[b.ID()] {
		t.Fatal("c didn't take the owner's roster")
	}
	heardBanned := chatC.Expect(said("am I still here?"))
	chatB2 := openChat(t, b, space, "Guest")
	_, _ = chatB2.Send("am I still here?")
	if _, err := heardBanned(within(2 * time.Second)); err == nil {
		t.Fatal("c heard a banned install")
	}
}

// Go and the Rust core in one space. Needs cargo build --example chat at the repository's root.
func TestLiveGoAndRustHearEachOther(t *testing.T) {
	url := liveHub(t)
	rust := "../target/debug/examples/chat"
	if _, err := os.Stat(rust); err != nil {
		t.Skip("no Rust chat example: cargo build --example chat")
	}
	owner, _ := GenerateKeys()
	space := CreateSpace("Interop", owner)
	h := connect(t, url, owner)
	chat := openChat(t, h, space, "Go")
	if _, err := chat.Send("said in Go before Rust came"); err != nil {
		t.Fatal(err)
	}

	fromRust := chat.Expect(func(e ChatEvent) bool { m, ok := e.(MessageEvent); return ok && m.Message.Name == "Rust" })
	cmd := exec.Command(rust, url, space.Link(), "Rust", "said in Rust", "--for", "4")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var heard []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			var line struct{ Text string }
			if json.Unmarshal(sc.Bytes(), &line) == nil && line.Text != "" {
				heard = append(heard, line.Text)
			}
		}
	}()
	e, err := fromRust(within(20 * time.Second))
	if err != nil {
		t.Fatal("Go didn't hear Rust:", err)
	}
	if text := e.(MessageEvent).Message.Text; text != "said in Rust" {
		t.Fatalf("heard %q", text)
	}
	if _, err := chat.Send("said in Go while Rust listens"); err != nil {
		t.Fatal(err)
	}
	<-done
	_ = cmd.Wait()
	if !slices.Contains(heard, "said in Go before Rust came") || !slices.Contains(heard, "said in Go while Rust listens") {
		t.Fatalf("Rust heard %q", heard)
	}
}

func TestLiveAHeldRosterIsBelievedWhereTheOwnerSignedItAndACloseSaysItsCode(t *testing.T) {
	url := liveHub(t)
	owner, _ := GenerateKeys()
	guest, _ := GenerateKeys()
	space := CreateSpace("Held roster", owner)
	// Signed by the owner and kept from before, but no longer among the room's newest packets (here: never said).
	next := FirstRoster(space.Owner, space.Kind).Next()
	next.Banned[guest.ID()] = true
	held := next.SignedBy(owner)

	chatB, err := OpenChat(context.Background(), connect(t, url, nil), space, "Guest", WithRoster(held))
	if err != nil {
		t.Fatal(err)
	}
	if r := chatB.Roster(); r.Version != held.Version || !r.Banned[guest.ID()] {
		t.Fatalf("held roster not taken: version %d", r.Version)
	}
	// One the owner didn't sign is not believed.
	forged := held.Clone()
	forged.Sig = ""
	chatC, err := OpenChat(context.Background(), connect(t, url, nil), space, "Guest", WithRoster(forged))
	if err != nil {
		t.Fatal(err)
	}
	if v := chatC.Roster().Version; v != 0 {
		t.Fatalf("unsigned roster taken: version %d", v)
	}

	// The same name and device again takes the first one's place: it is told 4409. Closing one's own says no code.
	closed := func(h *Hub) chan int {
		ch := make(chan int, 1)
		h.On(func(e HubEvent) {
			if c, ok := e.(ClosedEvent); ok {
				ch <- c.Code
			}
		})
		return ch
	}
	wait := func(ch chan int) int {
		select {
		case c := <-ch:
			return c
		case <-time.After(10 * time.Second):
			t.Fatal("no close")
			return -1
		}
	}
	d1, err := Connect(context.Background(), url, guest, "same device")
	if err != nil {
		t.Fatal(err)
	}
	replaced := closed(d1)
	d2, err := Connect(context.Background(), url, guest, "same device")
	if err != nil {
		t.Fatal(err)
	}
	if c := wait(replaced); c != 4409 {
		t.Fatalf("replaced said %d, not 4409", c)
	}
	mine := closed(d2)
	_ = d2.Close()
	if c := wait(mine); c != 0 {
		t.Fatalf("own close said %d, not 0", c)
	}
}
