package p2p

import (
	"encoding/json"
	"net"
	"testing"
	"time"
)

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

func TestSubnetHosts(t *testing.T) {
	cases := []struct {
		cidr        string
		n           int
		first, last string
	}{
		{"192.168.1.37/24", 253, "192.168.1.1", "192.168.1.254"},
		{"10.0.0.2/30", 1, "10.0.0.1", "10.0.0.1"},
		{"10.20.30.40/16", 1021, "10.20.28.1", "10.20.31.254"}, // capped to the /22
		{"10.0.0.1/31", 0, "", ""},
	}
	for _, c := range cases {
		ip, ipn, err := net.ParseCIDR(c.cidr)
		if err != nil {
			t.Fatal(err)
		}
		ipn.IP = ip
		got := subnetHosts(ipn)
		if len(got) != c.n {
			t.Fatalf("%s: got %d hosts, want %d", c.cidr, len(got), c.n)
		}
		if c.n == 0 {
			continue
		}
		if got[0].String() != c.first || got[len(got)-1].String() != c.last {
			t.Fatalf("%s: range %s-%s, want %s-%s", c.cidr, got[0], got[len(got)-1], c.first, c.last)
		}
		for _, h := range got {
			if h.Equal(ip) {
				t.Fatalf("%s: includes own address", c.cidr)
			}
		}
	}
}

// A beacon sent straight to a node gets a unicast reply, so a peer that
// can't receive broadcasts still learns about it; replies aren't answered.
func TestBeaconReply(t *testing.T) {
	const port = 47537
	a := newTestNode(t, "alice", "reply", port)
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	send := func(reply bool) {
		b, _ := json.Marshal(beacon{App: appName, V: protoVersion, ID: "00ff", Nick: "bob", Port: 9, Room: a.RoomTag(), Reply: reply})
		if _, err := c.WriteToUDP(b, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (beacon, error) {
		buf := make([]byte, 2048)
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		for {
			n, _, err := c.ReadFromUDP(buf)
			if err != nil {
				return beacon{}, err
			}
			var b beacon
			if json.Unmarshal(buf[:n], &b) == nil && b.ID == a.ID() {
				return b, nil
			}
		}
	}

	send(false)
	b, err := read()
	if err != nil {
		t.Fatal("no reply:", err)
	}
	if !b.Reply || b.Room != a.RoomTag() {
		t.Fatalf("bad reply %+v", b)
	}
	time.Sleep(1100 * time.Millisecond) // past the per-peer rate limit
	send(true)
	if b, err := read(); err == nil && b.Reply {
		t.Fatal("answered a reply")
	}
}
