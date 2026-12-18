// demobot runs two scripted lanchat peers (priya and sam) for recording the
// site demo; see scripts/demo/record.sh.
package main

import (
	"strings"
	"time"

	"github.com/Rahul-aithal/lanchat/p2p"
)

const room, port = "demo", 47610

func node(nick string) *p2p.Node {
	n, err := p2p.New(p2p.Config{Nick: nick, Room: room, Port: port, ListenPort: -1})
	if err != nil {
		panic(err)
	}
	n.Start()
	return n
}

func main() {
	priya, sam := node("priya"), node("sam")
	go func() { // sam's events are unused; keep the channel drained
		for range sam.Events() {
		}
	}()
	later := func(d time.Duration, n *p2p.Node, text string) {
		time.AfterFunc(d, func() { n.Send(text, "") })
	}
	joined, gotEnv, gotStandup, gotMove := false, false, false, false
	for ev := range priya.Events() {
		switch {
		case ev.Kind == p2p.EvJoin && ev.Peer.Nick == "alex" && !joined:
			joined = true
			later(2500*time.Millisecond, sam, "morning! pushed the login fix to main")
		case ev.Kind != p2p.EvMessage || ev.Msg.Nick != "alex":
		case strings.Contains(ev.Msg.Text, "staging") && !gotEnv:
			gotEnv = true
			later(1800*time.Millisecond, priya, "here you go:\n```bash\nexport API_URL=https://staging.internal:8443\nexport DATABASE_URL=postgres://app@staging-db:5432/app\nexport LOG_LEVEL=debug\n```")
		case strings.Contains(ev.Msg.Text, "10:30") && !gotStandup:
			gotStandup = true
			later(2000*time.Millisecond, sam, "can we push it to 10:45? still on a call")
		case strings.Contains(ev.Msg.Text, "10:45") && !gotMove:
			gotMove = true
			later(1500*time.Millisecond, priya, "works for me")
		}
	}
}
