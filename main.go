package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/rahul/lanchat/p2p"
	"github.com/rahul/lanchat/ui"
)

var version = "dev"

func defaultNick() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		name := u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 { // Windows: DOMAIN\user
			name = name[i+1:]
		}
		return name
	}
	if h, err := os.Hostname(); err == nil {
		return h
	}
	return "anon"
}

func main() {
	nick := flag.String("nick", defaultNick(), "your display name")
	room := flag.String("room", os.Getenv("LANCHAT_ROOM"), "room password; only people with the same password can talk (env LANCHAT_ROOM)")
	port := flag.Int("port", p2p.DefaultPort, "UDP discovery port (must match everyone else)")
	listen := flag.Int("listen", 0, "TCP port to accept connections on (default: same as -port, or random if busy)")
	connect := flag.String("connect", "", "comma-separated ip[:port] list to connect to directly")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("lanchat", version)
		return
	}

	node, err := p2p.New(p2p.Config{Nick: *nick, Room: *room, Port: *port, ListenPort: *listen})
	if err != nil {
		fmt.Fprintln(os.Stderr, "lanchat:", err)
		os.Exit(1)
	}
	node.Start()

	prog := tea.NewProgram(ui.New(node, *room), tea.WithAltScreen())
	go func() {
		for {
			select {
			case ev := <-node.Events():
				prog.Send(ev)
			case <-node.Done():
				return
			}
		}
	}()
	for _, addr := range strings.Split(*connect, ",") {
		if addr = strings.TrimSpace(addr); addr != "" {
			node.Connect(addr)
		}
	}

	_, err = prog.Run()
	node.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, "lanchat:", err)
		os.Exit(1)
	}
}
