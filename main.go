package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/user"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/Rahul-aithal/lanchat/p2p"
	"github.com/Rahul-aithal/lanchat/selfupdate"
	"github.com/Rahul-aithal/lanchat/ui"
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

// setup asks for the room password and name when they weren't given on the
// command line, so people who just double-click the binary can still join a
// private room. It reports whether it prompted (i.e. a human is at the
// keyboard and the window may close as soon as we exit).
func setup(nick, room *string, nickSet, roomSet bool) bool {
	if (nickSet && roomSet) || !term.IsTerminal(os.Stdin.Fd()) {
		return false
	}
	fmt.Println("lanchat " + version + " - chat with everyone on this Wi-Fi")
	fmt.Println()
	in := bufio.NewReader(os.Stdin)
	if !nickSet {
		fmt.Printf("Your name [%s]: ", *nick)
		if line, _ := in.ReadString('\n'); strings.TrimSpace(line) != "" {
			*nick = strings.TrimSpace(line)
		}
	}
	if !roomSet {
		fmt.Println("Room password: everyone who types the same password joins the same private,")
		fmt.Print("encrypted room. Press Enter for the public room: ")
		pw, err := term.ReadPassword(os.Stdin.Fd())
		fmt.Println()
		if err == nil {
			*room = strings.TrimSpace(string(pw))
		}
	}
	return true
}

func fail(err error, pause bool) {
	fmt.Fprintln(os.Stderr, "lanchat:", err)
	if pause {
		fmt.Fprint(os.Stderr, "Press Enter to exit.")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	os.Exit(1)
}

func runUpdate() error {
	ctx := context.Background()
	fmt.Println("Checking for updates…")
	tag, err := selfupdate.Latest(ctx)
	if err != nil {
		return err
	}
	if selfupdate.IsRelease(version) && !selfupdate.Newer(tag, version) {
		fmt.Printf("lanchat %s is the latest version.\n", version)
		return nil
	}
	fmt.Printf("Downloading lanchat %s (%s)…\n", tag, selfupdate.AssetName())
	if err := selfupdate.Update(ctx, tag); err != nil {
		return err
	}
	fmt.Printf("Updated to lanchat %s. Run lanchat to start it.\n", tag)
	return nil
}

func main() {
	nick := flag.String("nick", defaultNick(), "your display name")
	envRoom, envSet := os.LookupEnv("LANCHAT_ROOM")
	room := flag.String("room", envRoom, "room password; only people with the same password can talk (env LANCHAT_ROOM; asked at startup if not given, use --room \"\" for the public room)")
	port := flag.Int("port", p2p.DefaultPort, "UDP discovery port (must match everyone else)")
	listen := flag.Int("listen", 0, "TCP port to accept connections on (default: same as -port, or random if busy)")
	connect := flag.String("connect", "", "comma-separated ip[:port] list to connect to directly")
	showVersion := flag.Bool("version", false, "print version and exit")
	update := flag.Bool("update", false, "download and install the latest version, then exit")
	noCheck := flag.Bool("no-update-check", false, "don't check GitHub for a newer version at startup")
	flag.Parse()

	if *showVersion {
		fmt.Println("lanchat", version)
		return
	}
	selfupdate.Cleanup()
	if *update {
		if err := runUpdate(); err != nil {
			fmt.Fprintln(os.Stderr, "lanchat: update failed:", err)
			os.Exit(1)
		}
		return
	}
	set := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
	pause := setup(nick, room, set["nick"], set["room"] || envSet)

	node, err := p2p.New(p2p.Config{Nick: *nick, Room: *room, Port: *port, ListenPort: *listen})
	if err != nil {
		fail(err, pause)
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
	if !*noCheck {
		go func() {
			// Often there's no internet on a hotspot; stay quiet if so.
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if tag, err := selfupdate.Latest(ctx); err == nil && selfupdate.Newer(tag, version) {
				prog.Send(ui.Notice(fmt.Sprintf("lanchat %s is available (you have %s). Quit and run: lanchat --update", tag, version)))
			}
		}()
	}
	for _, addr := range strings.Split(*connect, ",") {
		if addr = strings.TrimSpace(addr); addr != "" {
			node.Connect(addr)
		}
	}

	_, err = prog.Run()
	node.Close()
	if err != nil {
		fail(err, pause)
	}
}
