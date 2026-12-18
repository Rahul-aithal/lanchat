// Package p2p implements serverless LAN chat: peers find each other with UDP
// broadcast beacons and talk over a full mesh of encrypted TCP connections.
package p2p

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	protoVersion     = 1
	appName          = "lanchat"
	DefaultPort      = 7531    // UDP discovery port (and default TCP port)
	MaxTextBytes     = 1 << 20 // max size of one message / shared file
	maxPeers         = 128
	beaconInterval   = 2 * time.Second
	pingInterval     = 10 * time.Second
	readTimeout      = 35 * time.Second
	writeTimeout     = 30 * time.Second
	handshakeTimeout = 5 * time.Second
	candidateTTL     = 30 * time.Second
	// While we're alone, beacons are also sent straight to every address on
	// the local subnet, for Wi-Fi that drops broadcasts but passes unicast.
	sweepDelay    = 3 * time.Second
	sweepInterval = 20 * time.Second
	sweepMaxHosts = 4096
	sweepMinBits  = 22 // larger subnets: sweep only the /22 around our address
)

// Message is a chat message (or shared file when File is set).
type Message struct {
	ID   string `json:"id"`
	From string `json:"from"`
	Nick string `json:"nick"`
	Text string `json:"text"`
	File string `json:"file,omitempty"`
	Time int64  `json:"time"` // unix millis
}

type PeerInfo struct {
	ID   string
	Nick string
	Addr string
}

type EventKind int

const (
	EvJoin EventKind = iota
	EvLeave
	EvNick
	EvMessage
	EvInfo
	EvError
)

type Event struct {
	Kind    EventKind
	Peer    PeerInfo
	OldNick string
	Msg     Message
	Text    string
}

type Config struct {
	Nick       string
	Room       string
	Port       int // UDP discovery port, shared by everyone on the LAN
	ListenPort int // TCP port; 0 = same as Port (random if busy), <0 = random
}

type wire struct {
	T     string     `json:"t"`
	V     int        `json:"v,omitempty"`
	ID    string     `json:"id,omitempty"`
	Nick  string     `json:"nick,omitempty"`
	Port  int        `json:"port,omitempty"`
	Msg   *Message   `json:"msg,omitempty"`
	Peers []peerAddr `json:"peers,omitempty"`
}

type peerAddr struct {
	ID   string `json:"id"`
	Addr string `json:"addr"`
}

type beacon struct {
	App  string `json:"app"`
	V    int    `json:"v"`
	ID   string `json:"id"`
	Nick string `json:"nick"`
	Port int    `json:"port"`
	Room string `json:"room"`
	// Reply marks a unicast answer to someone else's beacon. Replies are never
	// answered, so two nodes can't ping-pong.
	Reply bool `json:"r,omitempty"`
}

type candidate struct {
	addr              string
	first, last, next time.Time
	replied           time.Time
	fails             int
}

type peer struct {
	id        string
	nick      string // guarded by Node.mu
	addr      string
	conn      net.Conn
	canonical bool
	out       chan []byte
	done      chan struct{}
	once      sync.Once
}

func (p *peer) close() {
	p.once.Do(func() {
		close(p.done)
		p.conn.Close()
	})
}

type Node struct {
	cfg     Config
	id      string
	box     *box
	ln      net.Listener
	udp     *net.UDPConn
	tcpPort int

	events    chan Event
	done      chan struct{}
	closeOnce sync.Once

	sent, recv atomic.Uint64 // network bytes, TCP + UDP

	mu      sync.Mutex
	nick    string
	peers   map[string]*peer
	cands   map[string]*candidate
	dialing map[string]bool
	others  map[string]bool // IDs seen beaconing for a different room
}

// New creates a node. Discovery failures are reported as events rather than
// errors, since manual /connect still works without broadcast.
func New(cfg Config) (*Node, error) {
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	b, err := newBox(cfg.Room)
	if err != nil {
		return nil, err
	}
	n := &Node{
		cfg:     cfg,
		id:      randomID(8),
		box:     b,
		nick:    CleanNick(cfg.Nick),
		events:  make(chan Event, 256),
		done:    make(chan struct{}),
		peers:   map[string]*peer{},
		cands:   map[string]*candidate{},
		dialing: map[string]bool{},
		others:  map[string]bool{},
	}

	lp := cfg.ListenPort
	if lp == 0 {
		lp = cfg.Port
	} else if lp < 0 {
		lp = 0 // random
	}
	n.ln, err = net.Listen("tcp", ":"+strconv.Itoa(lp))
	if err != nil && cfg.ListenPort == 0 {
		n.ln, err = net.Listen("tcp", ":0") // another instance owns the default port
	}
	if err != nil {
		return nil, fmt.Errorf("listen tcp: %w", err)
	}
	n.tcpPort = n.ln.Addr().(*net.TCPAddr).Port

	lc := net.ListenConfig{Control: reuseControl}
	pc, uerr := lc.ListenPacket(context.Background(), "udp4", ":"+strconv.Itoa(cfg.Port))
	if uerr == nil {
		n.udp = pc.(*net.UDPConn)
	} else {
		go n.emit(Event{Kind: EvError, Text: "discovery disabled (" + uerr.Error() + "); use /connect ip:port"})
	}
	return n, nil
}

func (n *Node) Start() {
	go n.acceptLoop()
	go n.maintainLoop()
	if n.udp != nil {
		go n.beaconLoop()
		go n.recvLoop()
		go n.sweepLoop()
	}
}

func (n *Node) Events() <-chan Event  { return n.events }
func (n *Node) Done() <-chan struct{} { return n.done }
func (n *Node) ID() string            { return n.id }
func (n *Node) TCPPort() int          { return n.tcpPort }
func (n *Node) RoomTag() string       { return n.box.tag }

// Traffic returns the total bytes sent and received over the network.
func (n *Node) Traffic() (sent, recv uint64) { return n.sent.Load(), n.recv.Load() }

// countConn tallies TCP bytes for Traffic.
type countConn struct {
	net.Conn
	n *Node
}

func (c *countConn) Read(b []byte) (int, error) {
	k, err := c.Conn.Read(b)
	c.n.recv.Add(uint64(k))
	return k, err
}

func (c *countConn) Write(b []byte) (int, error) {
	k, err := c.Conn.Write(b)
	c.n.sent.Add(uint64(k))
	return k, err
}

func (n *Node) Nick() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.nick
}

func (n *Node) closed() bool {
	select {
	case <-n.done:
		return true
	default:
		return false
	}
}

func (n *Node) emit(ev Event) {
	select {
	case n.events <- ev:
	case <-n.done:
	}
}

// Close says goodbye to peers (best effort) and shuts everything down.
func (n *Node) Close() {
	n.closeOnce.Do(func() {
		bye := n.frame(wire{T: "bye"})
		n.mu.Lock()
		ps := make([]*peer, 0, len(n.peers))
		for _, p := range n.peers {
			ps = append(ps, p)
		}
		n.mu.Unlock()
		for _, p := range ps {
			select {
			case p.out <- bye:
			default:
			}
			select {
			case p.out <- nil: // tells the writer to close after flushing
			default:
				p.close()
			}
		}
		deadline := time.After(500 * time.Millisecond)
		for _, p := range ps {
			select {
			case <-p.done:
			case <-deadline:
			}
		}
		close(n.done)
		n.ln.Close()
		if n.udp != nil {
			n.udp.Close()
		}
		for _, p := range ps {
			p.close()
		}
	})
}

// ---- public actions ----

// Send broadcasts a message (or a file when file != "") to every peer.
func (n *Node) Send(text, file string) (Message, error) {
	if len(text) > MaxTextBytes {
		return Message{}, fmt.Errorf("message too large (%d KB, max %d KB)", len(text)/1024, MaxTextBytes/1024)
	}
	m := Message{ID: randomID(8), From: n.id, Nick: n.Nick(), Text: text, File: file, Time: time.Now().UnixMilli()}
	f := n.frame(wire{T: "chat", Msg: &m})
	if len(f) > maxFrame {
		return Message{}, errors.New("message too large after encoding")
	}
	n.broadcast(f)
	return m, nil
}

func (n *Node) SetNick(nick string) string {
	nick = CleanNick(nick)
	n.mu.Lock()
	n.nick = nick
	n.mu.Unlock()
	n.broadcast(n.frame(wire{T: "nick", Nick: nick}))
	return nick
}

// Connect dials a peer manually (for networks that block broadcast).
func (n *Node) Connect(addr string) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, strconv.Itoa(DefaultPort))
	}
	go func() {
		conn, err := net.DialTimeout("tcp", addr, 4*time.Second)
		if err != nil {
			n.emit(Event{Kind: EvError, Text: "connect " + addr + ": " + err.Error()})
			return
		}
		p, err := n.handshake(conn, true)
		if err != nil {
			n.emit(Event{Kind: EvError, Text: "connect " + addr + ": " + err.Error()})
			return
		}
		if p == nil {
			n.emit(Event{Kind: EvInfo, Text: "already connected to " + addr})
			return
		}
		n.runPeer(p)
	}()
}

func (n *Node) Peers() []PeerInfo {
	n.mu.Lock()
	out := make([]PeerInfo, 0, len(n.peers))
	for _, p := range n.peers {
		out = append(out, PeerInfo{ID: p.id, Nick: p.nick, Addr: p.addr})
	}
	n.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Nick), strings.ToLower(out[j].Nick)
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// LocalAddrs returns this machine's LAN IPv4 addresses with the TCP port.
func (n *Node) LocalAddrs() []string {
	var out []string
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				out = append(out, net.JoinHostPort(ipn.IP.String(), strconv.Itoa(n.tcpPort)))
			}
		}
	}
	return out
}

// ---- connections ----

func (n *Node) frame(w wire) []byte {
	b, err := json.Marshal(w)
	if err != nil {
		panic(err)
	}
	return n.box.seal(b)
}

func (n *Node) broadcast(f []byte) {
	n.mu.Lock()
	ps := make([]*peer, 0, len(n.peers))
	for _, p := range n.peers {
		ps = append(ps, p)
	}
	n.mu.Unlock()
	for _, p := range ps {
		enqueue(p, f)
	}
}

func enqueue(p *peer, f []byte) {
	select {
	case p.out <- f:
	case <-p.done:
	default:
		p.close() // peer can't keep up; drop it, discovery will reconnect
	}
}

func (n *Node) acceptLoop() {
	for {
		c, err := n.ln.Accept()
		if err != nil {
			if n.closed() {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go func() {
			if p, _ := n.handshake(c, false); p != nil {
				n.runPeer(p)
			}
		}()
	}
}

// handshake exchanges encrypted hellos and registers the peer. It returns
// (nil, nil) when the connection is a duplicate or to ourselves.
func (n *Node) handshake(conn net.Conn, outbound bool) (*peer, error) {
	fail := func(err error) (*peer, error) { conn.Close(); return nil, err }
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(15 * time.Second)
	}
	conn = &countConn{Conn: conn, n: n}
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	if err := writeFrame(conn, n.frame(wire{T: "hello", V: protoVersion, ID: n.id, Nick: n.Nick(), Port: n.tcpPort})); err != nil {
		return fail(err)
	}
	data, err := readFrame(conn)
	if err != nil {
		return fail(err)
	}
	plain, err := n.box.open(data)
	if err != nil {
		return fail(errors.New("handshake rejected (different room password?)"))
	}
	var h wire
	if err := json.Unmarshal(plain, &h); err != nil || h.T != "hello" || !validID(h.ID) || h.Port <= 0 || h.Port > 65535 {
		return fail(errors.New("bad handshake"))
	}
	if h.ID == n.id {
		conn.Close()
		return nil, nil
	}
	conn.SetDeadline(time.Time{})

	host, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	dialer := h.ID
	if outbound {
		dialer = n.id
	}
	p := &peer{
		id:        h.ID,
		nick:      CleanNick(h.Nick),
		addr:      net.JoinHostPort(host, strconv.Itoa(h.Port)),
		conn:      conn,
		canonical: dialer == min(n.id, h.ID),
		out:       make(chan []byte, 256),
		done:      make(chan struct{}),
	}
	if !n.register(p) {
		conn.Close()
		return nil, nil
	}
	return p, nil
}

// register adds p, resolving duplicate connections deterministically: for a
// pair (a<b), the connection dialed by a wins on both ends.
func (n *Node) register(p *peer) bool {
	n.mu.Lock()
	if n.closed() || len(n.peers) >= maxPeers {
		n.mu.Unlock()
		return false
	}
	replaced := false
	if old := n.peers[p.id]; old != nil {
		if old.canonical || !p.canonical {
			n.mu.Unlock()
			return false
		}
		old.close()
		replaced = true
	}
	n.peers[p.id] = p
	if c := n.cands[p.id]; c != nil {
		c.fails = 0
	} else {
		now := time.Now()
		n.cands[p.id] = &candidate{addr: p.addr, first: now, last: now}
	}
	n.mu.Unlock()

	if !replaced {
		n.emit(Event{Kind: EvJoin, Peer: PeerInfo{ID: p.id, Nick: p.nick, Addr: p.addr}})
	}
	n.broadcast(n.peersFrame()) // let everyone learn about the newcomer
	return true
}

func (n *Node) unregister(p *peer) {
	n.mu.Lock()
	removed := n.peers[p.id] == p
	if removed {
		delete(n.peers, p.id)
	}
	nick := p.nick
	n.mu.Unlock()
	if removed && !n.closed() {
		n.emit(Event{Kind: EvLeave, Peer: PeerInfo{ID: p.id, Nick: nick, Addr: p.addr}})
	}
}

func (n *Node) peersFrame() []byte {
	n.mu.Lock()
	list := make([]peerAddr, 0, len(n.peers))
	for _, p := range n.peers {
		list = append(list, peerAddr{ID: p.id, Addr: p.addr})
	}
	n.mu.Unlock()
	return n.frame(wire{T: "peers", Peers: list})
}

func (n *Node) runPeer(p *peer) {
	go n.writeLoop(p)
	n.readLoop(p)
	p.close()
	n.unregister(p)
}

func (n *Node) writeLoop(p *peer) {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	write := func(f []byte) bool {
		p.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := writeFrame(p.conn, f); err != nil {
			p.close()
			return false
		}
		return true
	}
	for {
		select {
		case f := <-p.out:
			if f == nil {
				p.close()
				return
			}
			if !write(f) {
				return
			}
		case <-t.C:
			if !write(n.peersFrame()) { // doubles as keepalive
				return
			}
		case <-p.done:
			return
		}
	}
}

func (n *Node) readLoop(p *peer) {
	for {
		p.conn.SetReadDeadline(time.Now().Add(readTimeout))
		data, err := readFrame(p.conn)
		if err != nil {
			return
		}
		plain, err := n.box.open(data)
		if err != nil {
			return
		}
		var w wire
		if json.Unmarshal(plain, &w) != nil {
			continue
		}
		switch w.T {
		case "chat":
			if w.Msg == nil || len(w.Msg.Text) > MaxTextBytes {
				continue
			}
			m := *w.Msg
			n.mu.Lock()
			m.From, m.Nick = p.id, p.nick // never trust sender-supplied identity
			n.mu.Unlock()
			m.File = cleanFileName(m.File)
			n.emit(Event{Kind: EvMessage, Msg: m, Peer: PeerInfo{ID: p.id, Nick: m.Nick, Addr: p.addr}})
		case "nick":
			nick := CleanNick(w.Nick)
			n.mu.Lock()
			old := p.nick
			p.nick = nick
			n.mu.Unlock()
			if old != nick {
				n.emit(Event{Kind: EvNick, OldNick: old, Peer: PeerInfo{ID: p.id, Nick: nick, Addr: p.addr}})
			}
		case "peers":
			for _, pa := range w.Peers {
				if _, _, err := net.SplitHostPort(pa.Addr); err == nil {
					n.addCandidate(pa.ID, pa.Addr)
				}
			}
		case "bye":
			n.mu.Lock()
			delete(n.cands, p.id)
			n.mu.Unlock()
			return
		}
	}
}

// ---- discovery ----

func (n *Node) addCandidate(id, addr string) {
	if !validID(id) || id == n.id {
		return
	}
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.cands[id]
	if c == nil {
		if len(n.cands) >= maxPeers*2 {
			return
		}
		c = &candidate{first: now}
		n.cands[id] = c
	}
	c.addr, c.last = addr, now
}

// maintainLoop dials known-but-unconnected peers. The lower ID dials first;
// if that hasn't happened after a few seconds (e.g. broadcast only works one
// way) the higher ID dials too.
func (n *Node) maintainLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-n.done:
			return
		case <-t.C:
		}
		now := time.Now()
		n.mu.Lock()
		for id, c := range n.cands {
			if n.peers[id] != nil {
				c.last = now
				continue
			}
			if now.Sub(c.last) > candidateTTL {
				delete(n.cands, id)
				continue
			}
			if n.dialing[id] || now.Before(c.next) {
				continue
			}
			if n.id < id || now.Sub(c.first) > 4*time.Second {
				n.dialing[id] = true
				go n.dial(id, c.addr)
			}
		}
		n.mu.Unlock()
	}
}

func (n *Node) dial(id, addr string) {
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	var p *peer
	if err == nil {
		p, err = n.handshake(conn, true)
	}
	n.mu.Lock()
	delete(n.dialing, id)
	if err != nil {
		if c := n.cands[id]; c != nil {
			c.fails++
			c.next = time.Now().Add(min(30*time.Second, time.Second<<min(c.fails, 5)))
		}
	}
	n.mu.Unlock()
	if p != nil {
		n.runPeer(p)
	}
}

func (n *Node) beaconBytes(reply bool) []byte {
	b, _ := json.Marshal(beacon{App: appName, V: protoVersion, ID: n.id, Nick: n.Nick(), Port: n.tcpPort, Room: n.box.tag, Reply: reply})
	return b
}

func (n *Node) sendUDP(b []byte, to *net.UDPAddr) {
	if w, err := n.udp.WriteToUDP(b, to); err == nil {
		n.sent.Add(uint64(w))
	}
}

func (n *Node) beaconLoop() {
	t := time.NewTicker(beaconInterval)
	defer t.Stop()
	for {
		b := n.beaconBytes(false)
		for _, ip := range broadcastAddrs() {
			n.sendUDP(b, &net.UDPAddr{IP: ip, Port: n.cfg.Port})
		}
		select {
		case <-n.done:
			return
		case <-t.C:
		}
	}
}

// sweepLoop sends unicast beacons across the local subnet while we have no
// peers. Some access points filter broadcast between Wi-Fi clients but still
// forward unicast; one sweep is enough, since peer exchange does the rest.
func (n *Node) sweepLoop() {
	t := time.NewTicker(sweepInterval)
	defer t.Stop()
	first := time.After(sweepDelay)
	for {
		select {
		case <-n.done:
			return
		case <-first:
		case <-t.C:
		}
		n.mu.Lock()
		alone := len(n.peers) == 0
		n.mu.Unlock()
		if !alone {
			continue
		}
		b := n.beaconBytes(false)
		for i, ip := range sweepTargets() {
			if i%16 == 15 { // pace it so ARP and the AP aren't flooded
				select {
				case <-n.done:
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
			n.sendUDP(b, &net.UDPAddr{IP: ip, Port: n.cfg.Port})
		}
	}
}

func (n *Node) recvLoop() {
	buf := make([]byte, 2048)
	for {
		sz, from, err := n.udp.ReadFromUDP(buf)
		if err != nil {
			if n.closed() {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		n.recv.Add(uint64(sz))
		var b beacon
		if json.Unmarshal(buf[:sz], &b) != nil || b.App != appName || b.Port <= 0 || b.Port > 65535 || !validID(b.ID) || b.ID == n.id {
			continue
		}
		if b.Room != n.box.tag {
			n.noteOtherRoom(b)
			continue
		}
		n.addCandidate(b.ID, net.JoinHostPort(from.IP.String(), strconv.Itoa(b.Port)))
		// Answer directly so the sender learns about us even when it can't
		// receive broadcasts (e.g. a firewall that only lets in replies to
		// traffic it sent): it can then dial us.
		if !b.Reply && n.shouldReply(b.ID) {
			n.sendUDP(n.beaconBytes(true), from)
		}
	}
}

// shouldReply rate-limits beacon replies to unconnected peers.
func (n *Node) shouldReply(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.cands[id]
	if c == nil || n.peers[id] != nil {
		return false
	}
	now := time.Now()
	if now.Sub(c.replied) < time.Second {
		return false
	}
	c.replied = now
	return true
}

// noteOtherRoom tells the user, once per peer, that someone nearby is
// running lanchat with a different room password; otherwise that looks
// exactly like discovery being broken.
func (n *Node) noteOtherRoom(b beacon) {
	n.mu.Lock()
	if n.others[b.ID] || len(n.others) >= maxPeers {
		n.mu.Unlock()
		return
	}
	n.others[b.ID] = true
	n.mu.Unlock()
	n.emit(Event{Kind: EvInfo, Text: CleanNick(b.Nick) + " is running lanchat on this network but in a different room (different password, or public vs private). Use the same room password to chat."})
}

// sweepTargets lists every host address on the machine's IPv4 subnets
// (capped at the /22 around our own address on big networks).
func sweepTargets() []net.IP {
	seen := map[string]bool{}
	var out []net.IP
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagRunning == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			for _, ip := range subnetHosts(ipn) {
				if k := ip.String(); !seen[k] && len(out) < sweepMaxHosts {
					seen[k] = true
					out = append(out, ip)
				}
			}
		}
	}
	return out
}

// subnetHosts returns the host addresses of ipn other than ipn.IP itself.
func subnetHosts(ipn *net.IPNet) []net.IP {
	ip4 := ipn.IP.To4()
	if ip4 == nil || len(ipn.Mask) != net.IPv4len {
		return nil
	}
	ones, _ := ipn.Mask.Size()
	if ones > 30 {
		return nil
	}
	ones = max(ones, sweepMinBits)
	self := binary.BigEndian.Uint32(ip4)
	mask := ^uint32(0) << (32 - ones)
	netw := self & mask
	bcast := netw | ^mask
	out := make([]net.IP, 0, bcast-netw-1)
	for h := netw + 1; h < bcast; h++ {
		if h == self {
			continue
		}
		ip := make(net.IP, 4)
		binary.BigEndian.PutUint32(ip, h)
		out = append(out, ip)
	}
	return out
}

// broadcastAddrs returns the directed broadcast address of every active IPv4
// interface plus the limited broadcast address, so beacons reach all LANs the
// machine is on (Wi-Fi, hotspot, ethernet) regardless of the default route.
func broadcastAddrs() []net.IP {
	seen := map[string]bool{}
	out := []net.IP{net.IPv4bcast}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipn.IP.To4()
			if ip4 == nil || len(ipn.Mask) != net.IPv4len {
				continue
			}
			bc := make(net.IP, 4)
			for i := range bc {
				bc[i] = ip4[i] | ^ipn.Mask[i]
			}
			if !seen[bc.String()] {
				seen[bc.String()] = true
				out = append(out, bc)
			}
		}
	}
	return out
}

// ---- validation ----

func validID(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	for _, r := range id {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

// CleanNick strips control characters and limits length.
func CleanNick(s string) string {
	var b strings.Builder
	cnt := 0
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsSpace(r) {
			r = '_'
		}
		b.WriteRune(r)
		if cnt++; cnt >= 24 {
			break
		}
	}
	if b.Len() == 0 {
		return "anon"
	}
	return b.String()
}

func cleanFileName(s string) string {
	s = strings.ReplaceAll(s, "\\", "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			continue
		}
		b.WriteRune(r)
	}
	s = strings.TrimSpace(b.String())
	if s == "." || s == ".." || len(s) > 128 {
		return "file.txt"
	}
	return s
}
