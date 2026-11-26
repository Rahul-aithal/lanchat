package p2p

import "testing"

func TestAutoDiscovery(t *testing.T) {
	if len(broadcastAddrs()) < 2 {
		t.Skip("no broadcast-capable interface")
	}
	const port = 47535
	a := newTestNode(t, "alice", "disc", port)
	b := newTestNode(t, "bob", "disc", port)
	x := newTestNode(t, "other-room", "nope", port)
	waitFor(t, "discovery", func() bool { return len(a.Peers()) == 1 && len(b.Peers()) == 1 })
	if len(x.Peers()) != 0 {
		t.Fatal("other room joined")
	}
}
