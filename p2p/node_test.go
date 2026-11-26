package p2p

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newTestNode(t *testing.T, nick, room string, port int) *Node {
	t.Helper()
	n, err := New(Config{Nick: nick, Room: room, Port: port, ListenPort: -1})
	if err != nil {
		t.Fatal(err)
	}
	n.Start()
	t.Cleanup(n.Close)
	return n
}

func addr(n *Node) string { return "127.0.0.1:" + strconv.Itoa(n.TCPPort()) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func nextMsg(t *testing.T, n *Node) Message {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-n.Events():
			if ev.Kind == EvMessage {
				return ev.Msg
			}
		case <-timeout:
			t.Fatal("no message received")
		}
	}
}

func TestMeshAndMessages(t *testing.T) {
	const port = 47531
	a := newTestNode(t, "alice", "secret", port)
	b := newTestNode(t, "bob", "secret", port)
	c := newTestNode(t, "carol", "secret", port)

	// Only a chain is dialed manually; peer exchange must complete the mesh.
	b.Connect(addr(a))
	c.Connect(addr(b))
	for _, n := range []*Node{a, b, c} {
		waitFor(t, n.Nick()+" sees 2 peers", func() bool { return len(n.Peers()) == 2 })
	}

	code := "```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```"
	sent, err := a.Send(code, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []*Node{b, c} {
		got := nextMsg(t, n)
		if got.Text != code || got.From != a.ID() || got.Nick != "alice" || got.ID != sent.ID {
			t.Fatalf("bad message: %+v", got)
		}
	}

	big := strings.Repeat("token-ABC123 \"quoted\" \\ \n", 30000) // ~750 KB
	if _, err := c.Send(big, "dump.txt"); err != nil {
		t.Fatal(err)
	}
	if got := nextMsg(t, a); got.Text != big || got.File != "dump.txt" {
		t.Fatal("large file mismatch")
	}

	b.SetNick("bobby")
	waitFor(t, "nick change", func() bool {
		for _, p := range a.Peers() {
			if p.Nick == "bobby" {
				return true
			}
		}
		return false
	})

	// Graceful leave
	c.Close()
	waitFor(t, "carol leaves", func() bool { return len(a.Peers()) == 1 && len(b.Peers()) == 1 })
}

func TestWrongRoomRejected(t *testing.T) {
	const port = 47532
	a := newTestNode(t, "alice", "one", port)
	b := newTestNode(t, "eve", "two", port)
	b.Connect(addr(a))
	time.Sleep(time.Second)
	if len(a.Peers()) != 0 || len(b.Peers()) != 0 {
		t.Fatal("nodes in different rooms connected")
	}
}

func TestSimultaneousDialDedup(t *testing.T) {
	const port = 47533
	a := newTestNode(t, "alice", "", port)
	b := newTestNode(t, "bob", "", port)
	for i := 0; i < 5; i++ {
		a.Connect(addr(b))
		b.Connect(addr(a))
	}
	waitFor(t, "connected", func() bool { return len(a.Peers()) == 1 && len(b.Peers()) == 1 })
	time.Sleep(500 * time.Millisecond)
	if len(a.Peers()) != 1 || len(b.Peers()) != 1 {
		t.Fatal("duplicate resolution left nodes disconnected")
	}
	if _, err := a.Send("hello", ""); err != nil {
		t.Fatal(err)
	}
	if nextMsg(t, b).Text != "hello" {
		t.Fatal("message lost after dedup")
	}
}

func TestReconnectAfterDrop(t *testing.T) {
	const port = 47534
	a := newTestNode(t, "alice", "", port)
	b := newTestNode(t, "bob", "", port)
	b.Connect(addr(a))
	waitFor(t, "connected", func() bool { return len(a.Peers()) == 1 })
	// Kill the TCP connection abruptly (like Wi-Fi blipping).
	a.mu.Lock()
	for _, p := range a.peers {
		p.conn.Close()
	}
	a.mu.Unlock()
	waitFor(t, "reconnected", func() bool {
		return len(a.Peers()) == 1 && len(b.Peers()) == 1
	})
}

func TestBroadcastAddrs(t *testing.T) {
	for _, ip := range broadcastAddrs() {
		if ip.To4() == nil {
			t.Fatalf("non-IPv4 broadcast %v", ip)
		}
	}
	_ = net.IPv4bcast
}
